// Passkey-protected sudo password storage (browser only).
//
// Uses the WebAuthn PRF extension: the authenticator evaluates a per-credential
// HMAC secret only after user verification (biometric/PIN). The browser derives
// an AES-256-GCM key from that secret via HKDF, encrypts the password, and keeps
// only {credential id, iv, ciphertext} in localStorage for this origin. The
// plaintext and derived key stay in page memory; no server endpoint is involved.

const STORAGE_KEY = 'sandboxd.sudo-passkey.v1';
const PRF_SALT = new TextEncoder().encode('sandboxd sudo password v1');
const HKDF_INFO = new TextEncoder().encode('sandboxd sudo password aes-gcm v1');

interface StoredSudoPasskey {
  version: 1;
  credential_id: string;
  iv: string;
  ciphertext: string;
}

type PrfResults = {
  prf?: { enabled?: boolean; results?: { first?: ArrayBuffer } };
};

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage;
  } catch {
    return null;
  }
}

function readStored(): StoredSudoPasskey | null {
  try {
    const raw = storage()?.getItem(STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<StoredSudoPasskey>;
    if (
      parsed.version !== 1 ||
      typeof parsed.credential_id !== 'string' ||
      typeof parsed.iv !== 'string' ||
      typeof parsed.ciphertext !== 'string'
    ) {
      return null;
    }
    return parsed as StoredSudoPasskey;
  } catch {
    return null;
  }
}

export function hasSavedSudoPasskey(): boolean {
  return readStored() !== null;
}

export function removeSavedSudoPasskey(): void {
  try {
    storage()?.removeItem(STORAGE_KEY);
  } catch {
    // ignore unavailable storage
  }
}

function isIpHostname(hostname: string): boolean {
  const host = hostname.replace(/^\[|\]$/g, '');
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(host) || host.includes(':');
}

/** Human-readable reason the environment cannot use passkey encryption, or null. */
export function sudoPasskeySupportError(): string | null {
  if (typeof window === 'undefined') return 'Passkeys are only available in the browser.';
  if (!window.isSecureContext) {
    return 'Passkeys need a secure context: open the UI over HTTPS or at http://localhost.';
  }
  if (typeof PublicKeyCredential === 'undefined' || !navigator.credentials) {
    return 'This browser does not support passkeys.';
  }
  if (!crypto?.subtle) return 'This browser does not expose Web Crypto.';
  if (!window.location.hostname || isIpHostname(window.location.hostname)) {
    return 'Passkeys cannot be bound to an IP address. Open the UI at http://localhost:8080/ui/ or an HTTPS hostname.';
  }
  return null;
}

function randomBytes(length: number): Uint8Array<ArrayBuffer> {
  return crypto.getRandomValues(new Uint8Array(length));
}

function bytesToBase64(bytes: ArrayBuffer | Uint8Array): string {
  const view = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let binary = '';
  for (let i = 0; i < view.length; i++) binary += String.fromCharCode(view[i]!);
  return btoa(binary);
}

function base64ToBytes(value: string): Uint8Array<ArrayBuffer> {
  const binary = atob(value);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

function base64UrlToBytes(value: string): Uint8Array<ArrayBuffer> {
  const base64 = value.replace(/-/g, '+').replace(/_/g, '/');
  return base64ToBytes(base64.padEnd(Math.ceil(base64.length / 4) * 4, '='));
}

function prfOutputOf(credential: PublicKeyCredential): ArrayBuffer | null {
  const results = credential.getClientExtensionResults() as PrfResults;
  return results.prf?.results?.first ?? null;
}

function prfExtensions(): AuthenticationExtensionsClientInputs {
  return { prf: { eval: { first: PRF_SALT } } } as unknown as AuthenticationExtensionsClientInputs;
}

async function deriveAesKey(prfOutput: ArrayBuffer): Promise<CryptoKey> {
  const baseKey = await crypto.subtle.importKey(
    'raw',
    new Uint8Array(prfOutput),
    'HKDF',
    false,
    ['deriveKey'],
  );
  return crypto.subtle.deriveKey(
    { name: 'HKDF', hash: 'SHA-256', salt: PRF_SALT, info: HKDF_INFO },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}

function friendlyError(err: unknown): Error {
  if (err instanceof DOMException) {
    if (err.name === 'NotAllowedError') {
      return new Error('Passkey request was canceled, timed out, or the passkey is unavailable.');
    }
    if (err.name === 'SecurityError') {
      return new Error('This origin cannot use passkeys. Open the UI via localhost or HTTPS.');
    }
  }
  return err instanceof Error ? err : new Error(String(err));
}

async function requestPrfOutput(credentialId: string): Promise<ArrayBuffer> {
  const assertion = (await navigator.credentials.get({
    publicKey: {
      challenge: randomBytes(32),
      allowCredentials: [{ id: base64UrlToBytes(credentialId), type: 'public-key' }],
      userVerification: 'required',
      timeout: 60_000,
      extensions: prfExtensions(),
    },
  })) as PublicKeyCredential | null;
  if (!assertion || assertion.type !== 'public-key') {
    throw new Error('Passkey verification failed.');
  }
  const output = prfOutputOf(assertion);
  if (!output) {
    throw new Error(
      'This passkey does not support PRF encryption. Use a passkey provider that does (iCloud Keychain, Google Password Manager, 1Password, a recent Windows Hello, or a PRF-capable security key).',
    );
  }
  return output;
}

async function encryptWithPrf(
  prfOutput: ArrayBuffer,
  password: string,
  credentialId: string,
): Promise<StoredSudoPasskey> {
  const key = await deriveAesKey(prfOutput);
  const iv = randomBytes(12);
  const ciphertext = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv },
    key,
    new TextEncoder().encode(password),
  );
  return {
    version: 1,
    credential_id: credentialId,
    iv: bytesToBase64(iv),
    ciphertext: bytesToBase64(ciphertext),
  };
}

async function createPasskeyWithPrf(): Promise<{ credentialId: string; prfOutput: ArrayBuffer }> {
  const credential = (await navigator.credentials.create({
    publicKey: {
      challenge: randomBytes(32),
      rp: { name: 'sandboxd' },
      user: {
        id: randomBytes(16),
        name: `sudo-password@${window.location.hostname}`,
        displayName: 'sandboxd sudo password',
      },
      pubKeyCredParams: [
        { alg: -7, type: 'public-key' },
        { alg: -257, type: 'public-key' },
      ],
      authenticatorSelection: { residentKey: 'preferred', userVerification: 'required' },
      timeout: 60_000,
      attestation: 'none',
      extensions: prfExtensions(),
    },
  })) as PublicKeyCredential | null;
  if (!credential || credential.type !== 'public-key') {
    throw new Error('Passkey creation failed.');
  }
  // Some authenticators only return PRF output on assertion, not creation.
  const prfOutput = prfOutputOf(credential) ?? (await requestPrfOutput(credential.id));
  return { credentialId: credential.id, prfOutput };
}

/** Create (or reuse) a passkey, encrypt `password`, and store only the ciphertext locally. */
export async function saveSudoPassword(password: string): Promise<void> {
  if (!password) throw new Error('Enter the sudo password first.');
  const unsupported = sudoPasskeySupportError();
  if (unsupported) throw new Error(unsupported);

  let stored: StoredSudoPasskey;
  try {
    // Replacing a saved password reuses the existing passkey instead of
    // leaving duplicate credentials in the provider.
    const existing = readStored();
    if (existing) {
      const prfOutput = await requestPrfOutput(existing.credential_id);
      stored = await encryptWithPrf(prfOutput, password, existing.credential_id);
    } else {
      const { credentialId, prfOutput } = await createPasskeyWithPrf();
      stored = await encryptWithPrf(prfOutput, password, credentialId);
    }
  } catch (err) {
    throw friendlyError(err);
  }

  try {
    const target = storage();
    if (!target) throw new Error('storage unavailable');
    target.setItem(STORAGE_KEY, JSON.stringify(stored));
  } catch {
    throw new Error('Could not store the encrypted password in this browser (storage is blocked or full).');
  }
}

/** Ask for the passkey, decrypt the saved password in memory, and return it. */
export async function unlockSudoPassword(): Promise<string> {
  const unsupported = sudoPasskeySupportError();
  if (unsupported) throw new Error(unsupported);
  const stored = readStored();
  if (!stored) {
    throw new Error('No sudo password is saved in this browser. Set it up in Settings → Sudo password.');
  }
  let prfOutput: ArrayBuffer;
  try {
    prfOutput = await requestPrfOutput(stored.credential_id);
  } catch (err) {
    throw friendlyError(err);
  }
  try {
    const key = await deriveAesKey(prfOutput);
    const plaintext = await crypto.subtle.decrypt(
      { name: 'AES-GCM', iv: base64ToBytes(stored.iv) },
      key,
      base64ToBytes(stored.ciphertext),
    );
    return new TextDecoder().decode(plaintext);
  } catch {
    throw new Error(
      'Could not decrypt the saved sudo password. Remove it and set it up again in Settings.',
    );
  }
}
