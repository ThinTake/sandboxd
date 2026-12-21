# sandboxd

**Your web AI agent can't touch your files. sandboxd fixes that.**

Agents like Gemini in the browser are smart — but they live in the cloud.
They can't see your workspace, run your code, or open a terminal. So you end
up copy-pasting files back and forth and running every command yourself.

sandboxd gives such an agent its own isolated computer — files, shell, and
code execution — exposed over MCP (Model Context Protocol), with a web UI so
you can watch, inspect, and take over at any time. That's why I built it: to
hand my local workspace to web-based agents that otherwise have no access to
my filesystem at all.

- **For agents:** an MCP endpoint at `/mcp` with `files`, `shell`, and `code`
  tool groups that can be enabled or disabled independently.
- **For you:** a web UI at `/ui/` with a file manager, a multi-tab code
  editor, and persistent terminals — plus a Monitor tab showing every agent
  action live.

![sandboxd web UI: file explorer, code editor, and terminal panel](repo-assets/ui.png)

```text
AI agent / MCP client ──Bearer──▶ POST /mcp ─┐
You in the browser    ──cookie──▶ /ui/ + API ┼─▶ sandboxd (Docker) ─▶ /workspace, shell, code
                                            ┘
```

## Quick start

Prerequisite: [Docker](https://docs.docker.com/get-docker/).

```bash
cp .env.example .env   # then set a long random SANDBOX_API_KEY in .env
                       # (e.g. `openssl rand -hex 32`)
docker compose up --build -d
docker compose ps      # wait for "(healthy)"
```

Then open <http://localhost:8080/ui/> and log in with your API key (`localhost`
rather than `127.0.0.1` if you want to use passkey-backed sudo password fill;
see [Security notes](#security-notes)). Your workspace persists in a Docker
volume across restarts; `docker compose down` stops it without deleting your
files.

Optional: set `SANDBOX_AGENT_PASSWORD` in `.env` to enable password-protected
`sudo` (any command) inside the container. Successful auth is
cached per terminal for 15 minutes. The web UI can also fill sudo prompts
using a passkey-protected password saved in your browser; configure it in
Settings → Sudo password.

## Connect your agent

Point any MCP client at the endpoint with your API key:

```json
{
  "mcpServers": {
    "sandboxd": {
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <your-api-key>" }
    }
  }
}
```

Tools provided:

| Group | Tools |
|---|---|
| `files` | `read`, `glob`, `grep`, `edit`, `write`, `patch`, `delete` |
| `shell` | `shell`, `shell_output`, `shell_kill`, `install_toolchain` |
| `code` | `code_run` (Python, Node, Go, Rust, Bash) |

Go, Node, and Rust are installed on demand (via `install_toolchain` or
`install-go` / `install-node` / `install-rust` in a shell) instead of being
baked into the image; Python and Bash come preinstalled.

**Remote / cloud agents** (e.g. Gemini on the web) can't reach
`127.0.0.1`. Publish the sandbox through the bundled Cloudflare Tunnel
profile instead:

```bash
# set CLOUDFLARE_TUNNEL_TOKEN in .env first
docker compose --profile tunnel up --build -d
```

Then give your agent the tunnel's public `/mcp` URL. Keep
`SANDBOX_API_KEY` secret either way — anyone holding it fully controls the
sandbox.

## Configuration

Authentication is selected with `SANDBOX_AUTH_MODE` (`auth.mode` in YAML):

- `bearer` (default) — existing API key and session-cookie auth. In this mode
  `SANDBOX_API_KEY` is required; the daemon refuses to start without a key.
- `oidc` — OpenID Connect SSO for the web UI and OAuth 2.1 bearer access tokens
  for `/mcp`. API keys from bearer mode are not accepted in this mode.
- `none` — no authentication (local development only).

Everything else has sensible defaults and can be set via environment
variables (`SANDBOX_*`), a YAML config file (see
[`config.example.yaml`](config.example.yaml)), or both — env vars win.
Notable knobs: listen address (`:8080`), workspace directory (`/workspace`),
and disabling tool groups you don't need (e.g.
`SANDBOX_TOOLS_SHELL_ENABLED=false`).

### OIDC / OAuth 2.1

Set `SANDBOX_AUTH_MODE=oidc` and configure:

```bash
SANDBOX_AUTH_OIDC_ISSUER=https://idp.example.com
SANDBOX_AUTH_OIDC_CLIENT_ID=sandboxd
SANDBOX_AUTH_OIDC_CLIENT_SECRET=          # optional; leave empty for a PKCE public client
SANDBOX_AUTH_OIDC_PUBLIC_URL=https://sandbox.example.com
SANDBOX_AUTH_OIDC_SCOPES=openid,profile,email   # must include openid
SANDBOX_AUTH_OIDC_MCP_AUDIENCE=https://sandbox.example.com/mcp
SANDBOX_AUTH_OIDC_MCP_SCOPES=mcp:tools    # optional; scopes required on MCP access tokens
```

Register `<public_url>/api/v1/auth/oidc/callback` as the client's redirect URI.
The web UI uses authorization code flow with PKCE S256; `/api/v1/auth/status`
advertises `mode: "oidc"` and the login URL used by the login screen.

`/mcp` acts as an OAuth 2.1 resource server: unauthenticated requests return
`WWW-Authenticate` with `resource_metadata` pointing at the RFC 9728 Protected
Resource Metadata served at `/.well-known/oauth-protected-resource/mcp` (and
the root `/.well-known/oauth-protected-resource`). Access tokens must be JWTs
signed by the provider's JWKS with the configured issuer and `aud` equal to
`SANDBOX_AUTH_OIDC_MCP_AUDIENCE` (defaults to `<public_url>/mcp`). Tokens are
accepted only in the `Authorization: Bearer` header; cookies, query parameters,
and tokens for other audiences are rejected.

Optional OIDC logout:

- **RP-initiated logout:** if the provider metadata includes
  `end_session_endpoint`, signing out redirects the browser there with
  `id_token_hint`, `client_id`, and `post_logout_redirect_uri`
  (`SANDBOX_AUTH_OIDC_POST_LOGOUT_REDIRECT_URI`, default
  `<public_url>/ui/login` — register it with the provider).
- **Back-channel logout:** set `SANDBOX_AUTH_OIDC_BACKCHANNEL_LOGOUT=true`,
  register `<public_url>/api/v1/auth/oidc/backchannel-logout` with the
  provider, and the endpoint validates signed OIDC logout tokens (`iss`, `aud`,
  `iat`, `exp`, `jti`, `events`, no `nonce`, `sid`/`sub`) and revokes matching
  sessions server-side.

## Persist your environment

Runtime `apt` installs and user-level setup are lost when the container is
rebuilt. Two files in `./setup/` (mounted read-only at `/etc/sandboxd/setup/`)
restore them on start:

- `setup/packages.list` — APT packages, one per line. Root installs missing
  packages on every fresh container; a plain restart skips already-installed
  ones.
- `setup/bootstrap.sh` — runs once as `agent` on the first boot with fresh
  `/workspace` and `/home/agent` volumes. Use it to clone/pull repos,
  install toolchains (`install-node`, `install-go`, etc.), and restore
  pip/npm/uv packages. After it exits successfully, the entrypoint writes
  `~/.config/sandboxd/bootstrap.done`; later container rebuilds skip it.

After editing `bootstrap.sh`, re-run it with:

```bash
rm -f ~/.config/sandboxd/bootstrap.done
bash /etc/sandboxd/setup/bootstrap.sh && mkdir -p ~/.config/sandboxd && touch ~/.config/sandboxd/bootstrap.done
```

Setup errors are logged (`docker logs sandboxd`); `sandboxd` still starts, and
a failed bootstrap retries on the next container start. On a new machine,
clone the repo and recreate `.env` — `./setup/` comes with the checkout.
Private git repos need credentials available inside the container first.

## Security notes

- The port is bound to loopback by default. Plain HTTP is used, so only
  expose it deliberately (tunnel above) and with a long, random API key.
- The agent runs as a non-root user inside Docker, with no writable host bind
  mounts and no Docker socket by default. The read-only `./setup` mount is
  host-controlled: root only parses package names from `packages.list`;
  `bootstrap.sh` runs unprivileged as `agent`. Sudo allows any root command
  with the agent password and stays locked unless you set
  `SANDBOX_AGENT_PASSWORD` at build time. Successful sudo auth is cached per
  TTY for 15 minutes, so a web terminal can reuse it briefly.
- Treat the API key like a root password for the sandbox. Rotate it by
  restarting with a new value.

### Sudo password with a passkey (web UI)

With `SANDBOX_AGENT_PASSWORD` set, web terminals can pre-fill `sudo` password
prompts instead of making you paste a long random password every time. Open
the UI via `http://localhost:8080/ui/` (or your HTTPS tunnel hostname), go to
**Settings → Sudo password**, enter the agent account's password once, and
click **Save with passkey**. When a terminal shows
`[sudo] password for agent:`, a **Fill sudo password** button appears; click
it, approve with fingerprint, face, or PIN, and the password is decrypted in
the browser and typed into that terminal (followed by Enter). Typing manually
always keeps working.

How it works and what it protects:

- **Client-side encryption only.** The browser creates a WebAuthn passkey and
  uses the WebAuthn PRF extension (`hmac-secret`). After user verification, the
  authenticator returns a per-credential secret; the browser derives an
  AES-256-GCM key from it with HKDF and encrypts the password with a random
  IV. Only `{credential id, IV, ciphertext}` is stored in this browser's
  `localStorage` for this origin. The password and the encryption key are
  never stored on sandboxd, never sent to a backend for storage, and never
  written to a file in the container; this feature adds no server API or
  server-side key.
- **Unlocking requires user presence.** Every fill runs WebAuthn with
  `userVerification: "required"`; the authenticator must return the same PRF
  output before the AES key can be derived. Canceling the prompt leaves the
  terminal untouched. The fill button only appears when terminal output ends
  with the Debian `[sudo] password for …:` prompt, so unrelated prompts (ssh,
  passwd, etc.) are not filled.
- **What it does not protect.** During a fill, the decrypted password exists
  in page memory and is sent over the authenticated terminal WebSocket to the
  PTY, exactly like typed input. Anything that can execute script in the UI
  origin (for example XSS) or control the sandboxd process can observe it at
  that moment. This feature protects the password at rest in the browser and
  requires a human gesture per fill; it is not a boundary against a
  compromised UI or host. Sudo's per-TTY 15-minute timestamp cache still
  applies after the first successful auth.
- **Portability and recovery.** The encrypted blob is scoped to this browser
  and origin: another browser, a different profile, cleared site data, or
  another hostname (`localhost` vs a tunnel domain) needs setup again.
  Passkeys bind to a domain, not an IP address, so
  `http://127.0.0.1:8080` cannot use this feature; WebAuthn also requires a
  secure context (`http://localhost` or HTTPS). There is no server-side key
  escrow: if the passkey (and any synced copies) is lost, the encrypted blob
  cannot be decrypted; use **Remove** and set it up again.
- **Passkey provider support.** PRF support depends on the browser, OS, and
  passkey provider. Apple Passwords / iCloud Keychain, Google Password
  Manager, 1Password, a current Windows Hello on updated Windows 11
  24H2/25H2 with recent Chrome/Edge/Firefox, and PRF-capable security keys
  work. Chrome's local "profile" passkey store, Windows 10, and some
  providers do not; in that case setup reports that PRF is unavailable and
  manual entry remains available. Because decryption is entirely client-side,
  sandboxd does not verify WebAuthn assertions or need to trust a passkey
  server.

## Development

```bash
make web        # build the web UI into internal/webui/dist (required before go build/test)
make build      # web + build the sandboxd binary
make test       # web + go test ./...
make docker-build
```

The Go binary embeds the built web UI, so run `make web` before plain
`go build` / `go test` on a fresh checkout (the generated output is
gitignored). Docker builds handle this for you.

## AI-assisted

This project was built with AI assistance: AI coding agents helped write and
test the code, under the direction of the creator, Hardik Choudhary
(ThinTake), who reviews and maintains it.

## License

MIT — see [LICENSE](LICENSE). Copyright © 2026 ThinTake (Hardik Choudhary).
