<script lang="ts">
  import { onMount, type Snippet } from 'svelte';
  import { getAuthStatus, login } from '../lib/api';

  let { children }: { children: Snippet } = $props();

  type GateState = 'checking' | 'in' | 'out';
  let gateState = $state<GateState>('checking');
  let apiKey = $state('');
  let error = $state('');
  let busy = $state(false);

  onMount(async () => {
    try {
      const status = await getAuthStatus();
      gateState = status.authenticated ? 'in' : 'out';
    } catch {
      gateState = 'out';
    }
  });

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    busy = true;
    try {
      // POST /api/v1/auth/login {"api_key": "..."} — sets sandboxd_session.
      await login(apiKey.trim());
      apiKey = '';
      gateState = 'in';
    } catch (err) {
      error = err instanceof Error ? err.message : 'Login failed';
    } finally {
      busy = false;
    }
  }
</script>

{#if gateState === 'checking'}
  <div class="gate">
    <p class="muted">Checking session…</p>
  </div>
{:else if gateState === 'out'}
  <div class="gate">
    <form class="card" onsubmit={submit}>
      <h1>sandboxd</h1>
      <p class="muted">Enter your Bearer API key to continue.</p>
      <label>
        API key
        <input
          type="password"
          autocomplete="current-password"
          placeholder="Bearer API key"
          bind:value={apiKey}
          required
        />
      </label>
      {#if error}
        <p class="error" role="alert">{error}</p>
      {/if}
      <button type="submit" disabled={busy || !apiKey.trim()}>
        {busy ? 'Signing in…' : 'Sign in'}
      </button>
    </form>
  </div>
{:else}
  {@render children()}
{/if}

<style>
  .gate {
    height: 100%;
    display: flex;
    align-items: center;
    justify-content: center;
  }
  .card {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    width: min(340px, 90vw);
    padding: 1.5rem;
    border: 1px solid #3a3a3a;
    border-radius: 10px;
    background: #1e1e1e;
  }
  .card h1 {
    margin: 0;
    font-size: 1.4rem;
  }
  .card label {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    font-size: 0.85rem;
  }
  .card input {
    padding: 0.5rem;
    border-radius: 6px;
    border: 1px solid #555;
    background: #111;
    color: inherit;
  }
  .muted {
    color: #9a9a9a;
    margin: 0;
  }
  .error {
    color: #ff8787;
    margin: 0;
  }
</style>
