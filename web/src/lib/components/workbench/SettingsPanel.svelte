<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Field from '#lib/components/ui/field/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { Textarea } from '#lib/components/ui/textarea/index.js';
  import FingerprintIcon from '@lucide/svelte/icons/fingerprint';
  import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
  import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
  import SaveIcon from '@lucide/svelte/icons/save';
  import Trash2Icon from '@lucide/svelte/icons/trash-2';
  import { preferences } from '#lib/state/preferences.svelte.js';
  import { settings } from '#lib/state/settings.svelte.js';
  import { sudoPasskey } from '#lib/state/sudoPasskey.svelte.js';
  import { sudoPasskeySupportError } from '#lib/sudoPasskey.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';
  import ToolchainSection from './ToolchainSection.svelte';

  let { active }: { active: boolean } = $props();
  let loadAttempted = false;
  let sudoPassword = $state('');
  let sudoSaved = $state(false);
  const sudoSupportError = sudoPasskeySupportError();

  $effect(() => {
    if (active && !loadAttempted) {
      loadAttempted = true;
      if (!settings.loaded) void settings.load();
      if (!preferences.loaded) void preferences.load();
      if (!workspaceStore.loaded) void workspaceStore.load();
    }
  });

  function onInput() {
    settings.saved = false;
  }

  async function saveSudoPassword() {
    sudoSaved = false;
    const ok = await sudoPasskey.save(sudoPassword);
    if (ok) {
      sudoPassword = '';
      sudoSaved = true;
    }
  }

  function removeSudoPassword() {
    sudoPasskey.remove();
    sudoSaved = false;
    sudoPassword = '';
  }
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="shrink-0 border-b border-border/70 px-3 py-2">
    <h2 class="text-xs font-medium">Settings</h2>
    <p class="mt-0.5 text-[11px] text-muted-foreground">
      Web UI preferences and agent environment
    </p>
  </div>

  <div class="min-h-0 flex-1 overflow-y-auto p-3">
    <section aria-labelledby="web-ui-preferences-heading">
      <div class="flex items-center gap-2">
        <h3 id="web-ui-preferences-heading" class="text-xs font-medium">Web UI preferences</h3>
        {#if preferences.saving}
          <Spinner class="size-3.5" />
        {/if}
      </div>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        {preferences.persistent
          ? 'Saved in ~/.config/sandboxd/preferences.json on the persistent agent home.'
          : 'Session only — not persisted.'}
      </p>

      {#if preferences.loading && !preferences.loaded}
        <div class="flex items-center gap-2 py-3 text-xs text-muted-foreground">
          <Spinner />
          Loading preferences…
        </div>
      {:else}
        <div class="mt-3 space-y-3">
          <label class="flex cursor-pointer items-start gap-2.5">
            <input
              type="checkbox"
              class="mt-0.5 size-4 shrink-0 accent-primary disabled:opacity-50"
              checked={preferences.wordWrap}
              disabled={preferences.saving}
              onchange={(event) => void preferences.setWordWrap(event.currentTarget.checked)}
            />
            <span class="min-w-0">
              <span class="block text-xs font-medium">Word wrap in editor</span>
              <span class="block text-[11px] text-muted-foreground">
                Wrap long lines instead of scrolling horizontally.
              </span>
            </span>
          </label>

          <div>
            <span class="block text-xs font-medium">Markdown default open mode</span>
            <span class="mt-0.5 block text-[11px] text-muted-foreground">
              How Markdown files open from the explorer and links.
            </span>
            <div class="mt-1.5 flex flex-wrap gap-x-4 gap-y-2">
              <label class="flex cursor-pointer items-center gap-2 text-xs">
                <input
                  type="radio"
                  name="markdown-open-mode"
                  class="size-4 accent-primary disabled:opacity-50"
                  value="edit"
                  checked={preferences.markdownOpenMode === 'edit'}
                  disabled={preferences.saving}
                  onchange={() => void preferences.setMarkdownOpenMode('edit')}
                />
                Edit mode
              </label>
              <label class="flex cursor-pointer items-center gap-2 text-xs">
                <input
                  type="radio"
                  name="markdown-open-mode"
                  class="size-4 accent-primary disabled:opacity-50"
                  value="preview"
                  checked={preferences.markdownOpenMode === 'preview'}
                  disabled={preferences.saving}
                  onchange={() => void preferences.setMarkdownOpenMode('preview')}
                />
                Preview mode
              </label>
            </div>
          </div>
        </div>
      {/if}

      {#if preferences.error}
        <Alert variant="destructive" class="mt-3">
          <AlertTitle class="text-xs">
            {preferences.loaded ? 'Could not save preferences' : 'Could not load preferences'}
          </AlertTitle>
          <AlertDescription class="text-[11px]">
            <p class="break-words">{preferences.error}</p>
            {#if !preferences.loaded}
              <Button
                size="xs"
                variant="outline"
                class="mt-2"
                onclick={() => void preferences.load()}
              >
                <RotateCcwIcon data-icon="inline-start" />
                Retry
              </Button>
            {/if}
          </AlertDescription>
        </Alert>
      {/if}
    </section>

    <section class="mt-4 border-t border-border/70 pt-3" aria-labelledby="sudo-passkey-heading">
      <h3 id="sudo-passkey-heading" class="text-xs font-medium">Sudo password (passkey)</h3>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        Optional shortcut for <code>sudo</code> password prompts in web terminals. Uses a passkey
        instead of typing the agent password.
      </p>
      {#if sudoPasskey.configured}
        <p class="mt-2 text-xs text-muted-foreground">
          Saved in this browser — encrypted with a passkey.
        </p>
      {/if}

      {#if sudoSupportError}
        <Alert variant="destructive" class="mt-3">
          <AlertTitle class="text-xs">Passkey fill unavailable here</AlertTitle>
          <AlertDescription class="text-[11px]">
            <p class="break-words">{sudoSupportError}</p>
          </AlertDescription>
        </Alert>
      {:else}
        <form
          class="mt-3"
          onsubmit={(event) => {
            event.preventDefault();
            void saveSudoPassword();
          }}
        >
          <Field.FieldGroup>
            <Field.Field>
              <Field.FieldLabel for="sudo-password">Agent password</Field.FieldLabel>
              <Input
                id="sudo-password"
                name="sudo-password"
                type="password"
                autocomplete="off"
                placeholder="Password for the agent account"
                title="Encrypted in this browser before storage; the plaintext is not stored on sandboxd."
                bind:value={sudoPassword}
                disabled={sudoPasskey.saving}
                aria-describedby="sudo-password-hint"
                oninput={() => (sudoSaved = false)}
              />
              <Field.FieldDescription id="sudo-password-hint" class="text-[11px]">
                Encrypted in this browser with a key derived from a passkey (WebAuthn PRF) before
                storage. Only the encrypted blob and credential ID stay in this browser's
                <code>localStorage</code> for this site — the plaintext password is not stored on
                or uploaded to <code>sandboxd</code>. Each fill asks for your fingerprint, face, or
                PIN to decrypt it locally, then types it into the terminal (same as typing it
                yourself).
              </Field.FieldDescription>
            </Field.Field>
          </Field.FieldGroup>

          <div class="mt-3 flex flex-wrap items-center gap-2">
            <Button size="sm" type="submit" disabled={sudoPasskey.saving || !sudoPassword}>
              {#if sudoPasskey.saving}
                <Spinner data-icon="inline-start" />
              {:else}
                <FingerprintIcon data-icon="inline-start" />
              {/if}
              {sudoPasskey.saving
                ? 'Waiting for passkey…'
                : sudoPasskey.configured
                  ? 'Replace saved password'
                  : 'Save with passkey'}
            </Button>
            {#if sudoPasskey.configured}
              <Button
                size="sm"
                variant="outline"
                type="button"
                disabled={sudoPasskey.saving}
                onclick={removeSudoPassword}
              >
                <Trash2Icon data-icon="inline-start" />
                Remove
              </Button>
            {/if}
          </div>
        </form>

        {#if sudoPasskey.error}
          <Alert variant="destructive" class="mt-3">
            <AlertTitle class="text-xs">Could not save sudo password</AlertTitle>
            <AlertDescription class="text-[11px]">
              <p class="break-words">{sudoPasskey.error}</p>
            </AlertDescription>
          </Alert>
        {/if}
        {#if sudoSaved && sudoPasskey.configured}
          <p class="mt-2 text-xs text-muted-foreground" role="status">
            Saved with a passkey. Use “Fill sudo password” when sudo prompts in a terminal.
          </p>
        {/if}
      {/if}
    </section>

    <section class="mt-4 border-t border-border/70 pt-3" aria-labelledby="workspace-dir-heading">
      <h3 id="workspace-dir-heading" class="text-xs font-medium">Workspace directory</h3>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        Folder shown in Files, Git, and new terminals. Persisted on the agent home.
      </p>
      <div class="mt-2 flex flex-wrap items-center gap-2">
        <code class="min-w-0 flex-1 break-all rounded-md border border-border/60 bg-muted/20 px-2 py-1.5 text-[11px] text-muted-foreground"
          >{workspaceStore.dir || '…'}</code
        >
        <Button size="xs" variant="outline" onclick={() => (ui.openFolderDialog = true)}>
          <FolderOpenIcon data-icon="inline-start" />
          Open Folder…
        </Button>
      </div>
      {#if workspaceStore.error}
        <p class="mt-2 break-words text-[11px] text-destructive" role="alert">{workspaceStore.error}</p>
      {/if}
    </section>

    <section class="mt-4 border-t border-border/70 pt-3" aria-labelledby="shell-path-heading">
      <h3 id="shell-path-heading" class="text-xs font-medium">Agent shell PATH</h3>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        Extra directories for agent commands and new terminals
      </p>

      {#if settings.loading && !settings.loaded}
        <div class="flex items-center gap-2 py-4 text-xs text-muted-foreground">
          <Spinner />
          Loading settings…
        </div>
      {:else if settings.error && !settings.text && !settings.savedText && !settings.effectivePath}
        <Alert variant="destructive" class="mt-3">
          <AlertTitle>Could not load settings</AlertTitle>
          <AlertDescription>
            <p class="break-words">{settings.error}</p>
            <Button size="xs" variant="outline" class="mt-2" onclick={() => void settings.load()}>
              <RotateCcwIcon data-icon="inline-start" />
              Retry
            </Button>
          </AlertDescription>
        </Alert>
      {:else}
        <Field.FieldGroup class="mt-3">
          <Field.Field>
            <Field.FieldLabel for="shell-path-dirs">Extra PATH directories</Field.FieldLabel>
            <Textarea
              id="shell-path-dirs"
              rows={6}
              spellcheck="false"
              class="min-h-28 font-mono text-xs leading-relaxed"
              placeholder={'/home/agent/j2v-v0.1.17-linux-x64\n/opt/another-bin'}
              aria-describedby="shell-path-hint"
              bind:value={settings.text}
              oninput={onInput}
            />
            <Field.FieldDescription id="shell-path-hint">
              One directory per line, or comma-separated. Absolute paths; <code>~</code> expands to
              the agent's home. Prepended to <code>PATH</code> for agent shell commands,
              <code>code_run</code>, and new terminals. Applies to the next command immediately.
            </Field.FieldDescription>
          </Field.Field>
        </Field.FieldGroup>

        {#if settings.error}
          <Alert variant="destructive" class="mt-3">
            <AlertTitle>Could not save</AlertTitle>
            <AlertDescription>{settings.error}</AlertDescription>
          </Alert>
        {/if}
        {#if settings.saved && !settings.dirty}
          <p class="mt-3 text-xs text-muted-foreground" role="status">Saved.</p>
        {/if}

        <div class="mt-3 flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={settings.saving} onclick={() => void settings.save()}>
            {#if settings.saving}
              <Spinner data-icon="inline-start" />
            {:else}
              <SaveIcon data-icon="inline-start" />
            {/if}
            {settings.saving ? 'Saving…' : 'Save'}
          </Button>
          <span class="text-[11px] text-muted-foreground">
            {settings.persistent ? 'Persisted across restarts.' : 'Session only — not persisted.'}
          </span>
        </div>

        {#if settings.effectivePath}
          <div class="mt-4 border-t border-border/70 pt-3">
            <div class="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
              Effective PATH
            </div>
            <code class="mt-1 block break-all whitespace-pre-wrap text-[11px] leading-relaxed text-muted-foreground"
              >{settings.effectivePath}</code
            >
          </div>
        {/if}
      {/if}
    </section>

    <ToolchainSection {active} />
  </div>
</div>
