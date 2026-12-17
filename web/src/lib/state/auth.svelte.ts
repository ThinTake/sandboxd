import {
  getAuthStatus,
  login as apiLogin,
  logout as apiLogout,
  resetUnauthorizedNotification,
} from '#lib/api.js';

export type AuthState = 'idle' | 'checking' | 'in' | 'out' | 'expired' | 'error';

class Auth {
  status = $state<AuthState>('idle');
  error = $state('');

  async check(): Promise<void> {
    if (this.status === 'checking') return;
    this.status = 'checking';
    this.error = '';
    try {
      const result = await getAuthStatus();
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

  async logout(): Promise<void> {
    try {
      await apiLogout();
    } catch {
      // Proceed to login regardless; the cookie/session may already be gone.
    }
    resetUnauthorizedNotification();
    this.status = 'out';
  }

  markExpired() {
    if (this.status !== 'in' && this.status !== 'checking') return;
    this.status = 'expired';
  }
}

export const auth = new Auth();
