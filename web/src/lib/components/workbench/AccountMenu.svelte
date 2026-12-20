<script lang="ts">
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
  import LogOutIcon from '@lucide/svelte/icons/log-out';
  import UserIcon from '@lucide/svelte/icons/user';
  import { auth } from '#lib/state/auth.svelte.js';
  import { hasUnsavedWork, signOutAndReset } from '#lib/state/session.js';

  let { triggerClass = 'size-8 md:size-6' }: { triggerClass?: string } = $props();

  let confirmSignOut = $state(false);
  let signingOut = $state(false);

  function requestSignOut() {
    if (hasUnsavedWork()) confirmSignOut = true;
    else void doSignOut();
  }

  async function doSignOut() {
    signingOut = true;
    try {
      confirmSignOut = false;
      await signOutAndReset();
    } finally {
      signingOut = false;
    }
  }
</script>

<DropdownMenu.Root>
  <DropdownMenu.Trigger>
    {#snippet child({ props })}
      <Button
        {...props}
        size="icon-xs"
        variant="ghost"
        class={triggerClass}
        aria-label="Account menu"
        title="Account"
      >
        <UserIcon />
      </Button>
    {/snippet}
  </DropdownMenu.Trigger>
  <DropdownMenu.Content align="end" class="w-auto min-w-44">
    <DropdownMenu.Label>sandboxd session</DropdownMenu.Label>
    <DropdownMenu.Separator />
    {#if auth.mode === 'none'}
      <DropdownMenu.Label class="font-normal text-muted-foreground">
        Authentication disabled
      </DropdownMenu.Label>
    {:else}
      <DropdownMenu.Group>
        <DropdownMenu.Item onSelect={requestSignOut}>
          <LogOutIcon />
          Sign out
        </DropdownMenu.Item>
      </DropdownMenu.Group>
    {/if}
  </DropdownMenu.Content>
</DropdownMenu.Root>

<AlertDialog.Root open={confirmSignOut} onOpenChange={(open) => !open && (confirmSignOut = false)}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>Sign out with unsaved changes?</AlertDialog.Title>
      <AlertDialog.Description>
        Unsaved file edits and Settings changes in this browser will be discarded. Terminal
        shells keep running on the server.
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel disabled={signingOut}>Cancel</AlertDialog.Cancel>
      <AlertDialog.Action disabled={signingOut} onclick={() => void doSignOut()}>
        {signingOut ? 'Signing out…' : 'Sign Out'}
      </AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
