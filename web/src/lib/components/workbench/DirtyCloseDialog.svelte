<script lang="ts">
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { workbench } from '#lib/state/workbench.svelte.js';

  const pending = $derived(workbench.pendingClose);
  const doc = $derived(pending ? workbench.docs[pending.docId] : null);
  let saving = $state(false);

  async function saveAndClose() {
    saving = true;
    try {
      await workbench.savePendingClose();
    } finally {
      saving = false;
    }
  }

  function onOpenChange(open: boolean) {
    if (open || saving) return;
    workbench.cancelPendingClose();
  }
</script>

<AlertDialog.Root open={pending !== null} {onOpenChange}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>Save changes to “{doc?.name}”?</AlertDialog.Title>
      <AlertDialog.Description>
        Your changes will be lost if you don't save them.
      </AlertDialog.Description>
    </AlertDialog.Header>

    {#if doc?.saveError}
      <Alert variant="destructive" class="mx-6 mb-2 w-auto">
        <AlertTitle>Could not save</AlertTitle>
        <AlertDescription>{doc.saveError}</AlertDescription>
      </Alert>
    {/if}

    <AlertDialog.Footer>
      <AlertDialog.Cancel disabled={saving}>Cancel</AlertDialog.Cancel>
      <Button variant="outline" disabled={saving} onclick={() => workbench.discardPendingClose()}>
        Don't Save
      </Button>
      <Button disabled={saving} onclick={() => void saveAndClose()}>
        {#if saving}
          <Spinner data-icon="inline-start" />
        {/if}
        Save
      </Button>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
