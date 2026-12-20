<script lang="ts">
  import { page } from '$app/state';
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Card from '#lib/components/ui/card/index.js';
  import * as Field from '#lib/components/ui/field/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import BoxIcon from '@lucide/svelte/icons/box';
  import KeyRoundIcon from '@lucide/svelte/icons/key-round';
  import { auth } from '#lib/state/auth.svelte.js';

  let apiKey = $state('');
  let busy = $state(false);
  let ssoBusy = $state(false);

  const isOidc = $derived(auth.mode === 'oidc');
  const callbackError = $derived(
    page.url.searchParams.get('error') ? 'Sign-in failed. Please try again.' : '',
  );

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!apiKey.trim() || busy) return;
    busy = true;
    const ok = await auth.login(apiKey.trim());
    busy = false;
    if (ok) apiKey = '';
  }

  function startSso() {
    if (ssoBusy) return;
    ssoBusy = true;
    auth.startSsoLogin();
  }
</script>

<main class="relative flex h-dvh items-center justify-center overflow-hidden bg-background p-4 text-foreground">
  <div
    class="pointer-events-none absolute inset-0 bg-[radial-gradient(60%_50%_at_50%_0%,color-mix(in_oklch,var(--primary)_16%,transparent),transparent)]"
    aria-hidden="true"
  ></div>

  <Card.Root class="relative w-full max-w-sm border-border/80 bg-card/90 shadow-2xl backdrop-blur">
    <Card.Header class="gap-1.5">
      <div class="mb-1 flex items-center gap-2">
        <span class="flex size-8 items-center justify-center rounded-lg bg-primary/15 text-primary">
          <BoxIcon class="size-4" />
        </span>
        <span class="text-base font-semibold tracking-tight">sandboxd</span>
      </div>
      <Card.Title class="text-lg">Sign in to your workspace</Card.Title>
      <Card.Description>
        {#if isOidc}
          Sign in with your organization's identity provider. You will be redirected to complete
          authentication.
        {:else}
          Enter the API key configured for this sandbox. It is exchanged for an HttpOnly session
          cookie and never stored in the browser.
        {/if}
      </Card.Description>
    </Card.Header>

    <Card.Content>
      {#if auth.status === 'expired'}
        <Alert class="mb-4 px-3 py-2.5">
          <KeyRoundIcon />
          <AlertTitle class="text-xs">Session expired</AlertTitle>
          <AlertDescription class="text-xs">
            Sign in again to get back to your workspace. Open files and unsaved edits are kept
            in memory.
          </AlertDescription>
        </Alert>
      {/if}
      {#if callbackError}
        <Alert class="mb-4 px-3 py-2.5">
          <KeyRoundIcon />
          <AlertTitle class="text-xs">Sign-in failed</AlertTitle>
          <AlertDescription class="text-xs">{callbackError}</AlertDescription>
        </Alert>
      {/if}

      {#if isOidc}
        <Button type="button" class="w-full" onclick={startSso} disabled={ssoBusy}>
          {#if ssoBusy}
            <Spinner data-icon="inline-start" />
            Redirecting…
          {:else}
            Sign in with SSO
          {/if}
        </Button>
      {:else}
        <form onsubmit={submit}>
          <Field.FieldGroup>
            <Field.Field>
              <Field.FieldLabel for="api-key">API key</Field.FieldLabel>
              <Input
                id="api-key"
                type="password"
                autocomplete="current-password"
                placeholder="Bearer API key"
                bind:value={apiKey}
                aria-invalid={auth.error ? true : undefined}
                disabled={busy}
              />
              {#if auth.error}
                <Field.FieldDescription class="text-destructive" role="alert">
                  {auth.error}
                </Field.FieldDescription>
              {/if}
            </Field.Field>
            <Button type="submit" class="w-full" disabled={busy || !apiKey.trim()}>
              {#if busy}
                <Spinner data-icon="inline-start" />
                Signing in…
              {:else}
                Sign in
              {/if}
            </Button>
          </Field.FieldGroup>
        </form>
      {/if}
    </Card.Content>
  </Card.Root>
</main>
