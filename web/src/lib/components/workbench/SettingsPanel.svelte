<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Field from '#lib/components/ui/field/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { Textarea } from '#lib/components/ui/textarea/index.js';
  import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
  import SaveIcon from '@lucide/svelte/icons/save';
  import { settings } from '#lib/state/settings.svelte.js';
  import ToolchainSection from './ToolchainSection.svelte';

  let { active }: { active: boolean } = $props();
  let loadAttempted = false;

  $effect(() => {
    if (active && !loadAttempted) {
      loadAttempted = true;
      if (!settings.loaded) void settings.load();
    }
  });

  function onInput() {
    settings.saved = false;
  }
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="shrink-0 border-b border-border/70 px-3 py-2">
    <h2 class="text-xs font-medium">Agent shell PATH</h2>
    <p class="mt-0.5 text-[11px] text-muted-foreground">Extra directories for agent commands and new terminals</p>
  </div>

  <div class="min-h-0 flex-1 overflow-y-auto p-3">
    {#if settings.loading && !settings.loaded}
      <div class="flex items-center gap-2 py-4 text-xs text-muted-foreground">
        <Spinner />
        Loading settings…
      </div>
    {:else if settings.error && !settings.text && !settings.savedText && !settings.effectivePath}
      <Alert variant="destructive">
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
      <Field.FieldGroup>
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

    <ToolchainSection {active} />
  </div>
</div>
