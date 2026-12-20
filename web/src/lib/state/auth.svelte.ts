import {
  getAuthStatus,
  login as apiLogin,
  logout as apiLogout,
  resetUnauthorizedNotification,
} from '#lib/api.js';

export type AuthState = 'idle' | 'checking' | 'in' | 'out' | 'expired' | 'error';

class Auth {
  status = $state<AuthState>('idle');
  mode = $state('bearer');
  loginUrl = $state('');
  error = $state('');

  async check(): Promise<void> {
    if (this.status === 'checking') return;
    this.status = 'checking';
    this.error = '';
    try {
      const result = await getAuthStatus();
      this.mode = result.mode ?? 'bearer';
      this.loginUrl = result.login_url ?? '';
      if (result.authenticated) {
        this.status = 'in';
      } else {
        this.status = 'out';
      }
    } catch {
      this.error = 'Cannot reach sandboxd. Check that the daemon is running.';
      this.status = 'error';
    }
  }

  async login(apiKey: string): Promise<boolean> {
    this.error = '';
    try {
      await apiLogin(apiKey);
      resetUnauthorizedNotification();
      this.status = 'in';
      return true;
    } catch (err) {
      this.error = err instanceof Error ? err.message : 'Login failed';
      return false;
    }
  }

  startSsoLogin(): void {
    window.location.assign(this.loginUrl || '/api/v1/auth/oidc/login');
  }

  async logout(): Promise<void> {
    let redirectUrl: string | undefined;
    try {
      const result = await apiLogout();
      redirectUrl = result.redirect_url;
    } catch {
      // Proceed to login regardless; the cookie/session may already be gone.
    }
    resetUnauthorizedNotification();
    this.status = 'out';
    if (redirectUrl) {
      window.location.assign(redirectUrl);
    }
  }

  markExpired() {
    if (this.status !== 'in' && this.status !== 'checking') return;
    this.status = 'expired';
  }
}

export const auth = new Auth();
