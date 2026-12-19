<script lang="ts">
  import '../app.css';
  import { onDestroy, onMount } from 'svelte';
  import { goto } from '$app/navigation';
  import { page } from '$app/state';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { Toaster } from '#lib/components/ui/sonner/index.js';
  import BoxIcon from '@lucide/svelte/icons/box';
  import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
  import { setUnauthorizedHandler } from '#lib/api.js';
  import { auth } from '#lib/state/auth.svelte.js';
  import { preferences } from '#lib/state/preferences.svelte.js';
  import { settings } from '#lib/state/settings.svelte.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';

  let { children } = $props();

  const LOGIN_PATH = '/ui/login';
  const HOME_PATH = '/ui/';

  const onLogin = $derived(page.url.pathname === LOGIN_PATH);
  const showChildren = $derived(
    (auth.status === 'in' && !onLogin) ||
      ((auth.status === 'out' || auth.status === 'expired') && onLogin),
  );

  function onBeforeUnload(event: BeforeUnloadEvent) {
    if (workbench.hasDirtyDocs() || settings.dirty) {
      event.preventDefault();
      event.returnValue = '';
    }
  }

  onMount(() => {
    setUnauthorizedHandler(() => auth.markExpired());
    window.addEventListener('beforeunload', onBeforeUnload);
    void auth.check();
  });

  onDestroy(() => {
    window.removeEventListener('beforeunload', onBeforeUnload);
  });

  $effect(() => {
    if (auth.status === 'in' && onLogin) {
      void goto(HOME_PATH);
    } else if ((auth.status === 'out' || auth.status === 'expired') && !onLogin) {
      void goto(LOGIN_PATH);
    }
  });

  // Pause terminal sockets when the session ends/expires; resume them after
  // re-authentication. Editor documents stay in memory across the detour.
  $effect(() => {
    if (auth.status === 'in') {
      terminals.resume();
      void preferences.load();
    } else if (auth.status === 'out' || auth.status === 'expired') {
      terminals.pause();
    }
  });
</script>

{#if showChildren}
  {@render children()}
{:else if auth.status === 'error'}
  <main class="flex h-dvh items-center justify-center bg-background p-6 text-foreground">
    <div class="w-full max-w-sm rounded-xl border border-border bg-card p-6 text-center shadow-lg">
      <div class="mx-auto flex size-10 items-center justify-center rounded-lg bg-destructive/15 text-destructive">
        <BoxIcon class="size-5" />
      </div>
      <h1 class="mt-4 text-base font-semibold">sandboxd is unreachable</h1>
      <p class="mt-1.5 text-sm text-muted-foreground">{auth.error}</p>
      <Button class="mt-5" variant="secondary" onclick={() => void auth.check()}>
        <RotateCcwIcon data-icon="inline-start" />
        Retry
      </Button>
    </div>
  </main>
{:else}
  <main class="flex h-dvh items-center justify-center bg-background p-6 text-foreground">
    <div class="flex items-center gap-2 text-sm text-muted-foreground">
      <Spinner />
      Connecting to sandboxd…
    </div>
  </main>
{/if}

<Toaster theme="dark" position="bottom-right" closeButton />
