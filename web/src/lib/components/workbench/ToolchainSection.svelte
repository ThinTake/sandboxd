<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Progress } from '#lib/components/ui/progress/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import DownloadIcon from '@lucide/svelte/icons/download';
  import Trash2Icon from '@lucide/svelte/icons/trash-2';
  import {
    getInstallJob,
    getToolchains,
    installToolchain,
    uninstallToolchain,
    type ToolchainInfo,
  } from '#lib/api.js';
  import { formatUptime } from '#lib/processes.js';
  import { logLines, toolchainLabel } from '#lib/toolchains.js';

  let { active }: { active: boolean } = $props();

  interface InstallRun {
    jobID: string;
    tail: string;
    running: boolean;
    exitCode: number;
    timedOut: boolean;
    startedAt: number;
  }

  const POLL_MS = 2000;
  let statuses = $state<ToolchainInfo[]>([]);
  let installing = $state(false);
  let runs = $state<Record<string, InstallRun>>({});
  let versions = $state<Record<string, string>>({});
  let errors = $state<Record<string, string>>({});
  let loadError = $state('');
  let loaded = $state(false);
  let alive = true;
  let nowMs = $state(Date.now());

  const runningNames = $derived(
    Object.entries(runs)
      .filter(([, r]) => r.running)
      .map(([name]) => name),
  );
  const anyRunning = $derived(runningNames.length > 0);

  // Uninstall confirmation: name pending confirmation, and the one currently
  // being removed (buttons disable while unsettled).
  let confirmName = $state<string | null>(null);
  let uninstalling = $state<string | null>(null);
  const confirmInfo = $derived(statuses.find((s) => s.name === confirmName) ?? null);

  async function confirmUninstall() {
    const name = confirmName;
    if (!name || uninstalling) return;
    uninstalling = name;
    confirmName = null;
    try {
      await uninstallToolchain(name);
      if (!alive) return;
      const { [name]: _run, ...restRuns } = runs;
      runs = restRuns;
      const { [name]: _ver, ...restVersions } = versions;
      versions = restVersions;
      await load();
    } catch (err) {
      if (!alive) return;
      errors = {
        ...errors,
        [name]: err instanceof Error ? err.message : 'Failed to uninstall.',
      };
    } finally {
      uninstalling = null;
    }
  }

  async function load() {
    try {
      const resp = await getToolchains();
      if (!alive) return;
      statuses = resp.toolchains ?? [];
      installing = resp.installing === true;
      loaded = true;
      loadError = '';
    } catch (err) {
      if (!alive) return;
      loadError = err instanceof Error ? err.message : 'Failed to load toolchains.';
    }
  }

  async function pollRun(name: string, run: InstallRun) {
    try {
      const status = await getInstallJob(run.jobID);
      if (!alive) return;
      runs = {
        ...runs,
        [name]: { ...run, tail: status.tail, running: status.running, exitCode: status.exit_code, timedOut: status.timed_out },
      };
      requestAnimationFrame(() => {
        const el = document.getElementById(`install-log-${name}`);
        if (el) el.scrollTop = el.scrollHeight;
      });
      if (!status.running) {
        installing = false;
        void load();
      }
    } catch (err) {
      if (!alive) return;
      errors = { ...errors, [name]: err instanceof Error ? err.message : 'Failed to fetch install log.' };
    }
  }

  // Poll install logs only while the Settings tab is visible and expanded.
  $effect(() => {
    if (!active) return;
    if (!loaded) void load();
    if (!anyRunning) return;
    const timer = setInterval(() => {
      for (const [name, run] of Object.entries(runs)) {
        if (run.running) void pollRun(name, run);
      }
    }, POLL_MS);
    return () => clearInterval(timer);
  });

  // 1s ticker for the elapsed-time readout while an install runs.
  $effect(() => {
    if (!anyRunning) return;
    nowMs = Date.now();
    const timer = setInterval(() => (nowMs = Date.now()), 1000);
    return () => clearInterval(timer);
  });

  $effect(() => {
    return () => {
      alive = false;
    };
  });

  async function startInstall(info: ToolchainInfo) {
    const { [info.name]: _gone, ...restErrors } = errors;
    errors = restErrors;
    try {
      const res = await installToolchain(info.name, (versions[info.name] ?? '').trim());
      if (!alive) return;
      if (res.status === 'already_installed' || !res.job_id) {
        await load();
        return;
      }
      runs = {
        ...runs,
        [info.name]: {
          jobID: res.job_id,
          tail: '',
          running: true,
          exitCode: 0,
          timedOut: false,
          startedAt: Date.now(),
        },
      };
      installing = true;
    } catch (err) {
      if (!alive) return;
      errors = {
        ...errors,
        [info.name]: err instanceof Error ? err.message : 'Failed to start install.',
      };
      void load();
    }
  }
</script>

<div class="mt-4 border-t border-border/70 pt-3">
  <h3 class="text-xs font-medium">Language toolchains</h3>
  <p class="mt-0.5 text-[11px] text-muted-foreground">
    Go, Node.js, Rust, and Bun install on demand into the agent home (persisted in Docker). One
    install at a time. Leave the version empty for the default, or pin one (e.g. Go 1.24.5, Node
    20.18.0, Rust 1.82.0, Bun 1.2.19) to install — or reinstall — that exact version.
  </p>

  {#if loadError && !loaded}
    <Alert variant="destructive" class="mt-3">
      <AlertTitle class="text-xs">Toolchain installs unavailable</AlertTitle>
      <AlertDescription class="text-[11px]">{loadError}</AlertDescription>
    </Alert>
  {:else if !loaded}
    <div class="flex items-center gap-2 py-3 text-xs text-muted-foreground">
      <Spinner />
      Loading toolchains…
    </div>
  {:else}
    <div class="mt-2 space-y-3">
      {#each statuses as info (info.name)}
        {@const run = runs[info.name]}
        <div>
          <div class="flex items-center gap-2">
            <span class="text-xs font-medium">{toolchainLabel(info.name)}</span>
            <span class="font-mono text-[10px] text-muted-foreground">{info.binary}</span>
            {#if info.installed}
              <Badge variant="secondary" class="px-1.5 py-0 text-[10px] font-medium">
                {info.version || 'Installed'}
              </Badge>
            {:else if !run}
              <Badge variant="outline" class="px-1.5 py-0 text-[10px] font-medium">Not installed</Badge>
            {/if}
            <span class="ml-auto flex items-center gap-1.5">
              {#if !run?.running}
                <Input
                  class="h-7 w-28 px-2 font-mono text-[11px]"
                  value={versions[info.name] ?? ''}
                  placeholder={info.default_version}
                  aria-label={`${toolchainLabel(info.name)} version (empty for default ${info.default_version})`}
                  title={`Version to install (empty = default ${info.default_version})`}
                  spellcheck={false}
                  oninput={(e) => (versions = { ...versions, [info.name]: e.currentTarget.value })}
                />
              {/if}
              {#if info.installed && !run?.running && !(versions[info.name] ?? '').trim()}
                <!-- Installed state is shown by the version badge; no button
                     until a pinned version is entered (then it becomes Reinstall). -->
              {:else if run?.running}
                <Button size="xs" disabled>
                  <Spinner data-icon="inline-start" />
                  Installing…
                </Button>
              {:else}
                <Button
                  size="xs"
                  variant="secondary"
                  disabled={installing || anyRunning}
                  title={installing || anyRunning ? 'Another install is in progress' : `Install ${toolchainLabel(info.name)}`}
                  onclick={() => void startInstall(info)}
                >
                  <DownloadIcon data-icon="inline-start" />
                  {info.installed ? 'Reinstall' : 'Install'}
                </Button>
              {/if}
            </span>
          </div>

          {#if run}
            <div class="mt-1.5 space-y-1.5">
              {#if run.running}
                <div class="flex items-center gap-2">
                  <Progress value={null} class="h-1.5 flex-1" />
                  <span class="text-[10px] tabular-nums text-muted-foreground">
                    {formatUptime((nowMs - run.startedAt) / 1000)}
                  </span>
                </div>
              {:else if run.timedOut}
                <Alert variant="destructive">
                  <AlertTitle class="text-xs">Install timed out</AlertTitle>
                  <AlertDescription class="text-[11px]">Installer exceeded its time limit; see log below.</AlertDescription>
                </Alert>
              {:else if run.exitCode !== 0}
                <Alert variant="destructive">
                  <AlertTitle class="text-xs">Install failed (exit {run.exitCode})</AlertTitle>
                  <AlertDescription class="text-[11px]">See the install log below.</AlertDescription>
                </Alert>
              {:else}
                <p class="text-[11px] text-muted-foreground" role="status">
                  Installed in {formatUptime((nowMs - run.startedAt) / 1000)}. Refreshing status…
                </p>
              {/if}
              <pre
                id={`install-log-${info.name}`}
                class="max-h-40 overflow-y-auto rounded-md border border-border/60 bg-muted/20 p-2 font-mono text-[10px] leading-relaxed whitespace-pre-wrap break-words text-muted-foreground"
                >{logLines(run.tail).join('\n') || (run.running ? 'Waiting for installer output…' : 'No output.')}</pre
              >
            </div>
          {/if}

          {#if info.installed && info.managed && !run?.running}
            <div class="mt-1.5 flex justify-end">
              <Button
                size="xs"
                variant="outline"
                class="text-destructive hover:text-destructive"
                disabled={installing || anyRunning || uninstalling !== null}
                title={`Uninstall ${toolchainLabel(info.name)}`}
                onclick={() => (confirmName = info.name)}
              >
                {#if uninstalling === info.name}
                  <Spinner data-icon="inline-start" />
                  Uninstalling…
                {:else}
                  <Trash2Icon data-icon="inline-start" />
                  Uninstall
                {/if}
              </Button>
            </div>
          {/if}

          {#if errors[info.name]}
            <Alert variant="destructive" class="mt-1.5">
              <AlertTitle class="text-xs">Install failed to start</AlertTitle>
              <AlertDescription class="break-words text-[11px]">{errors[info.name]}</AlertDescription>
            </Alert>
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  <AlertDialog.Root
    open={confirmName !== null}
    onOpenChange={(open) => !open && (confirmName = null)}
  >
    <AlertDialog.Content>
      <AlertDialog.Header>
        <AlertDialog.Title>
          Uninstall {confirmInfo ? toolchainLabel(confirmInfo.name) : ''}?
        </AlertDialog.Title>
        <AlertDialog.Description>
          This removes the sandbox-managed
          {confirmInfo ? toolchainLabel(confirmInfo.name) : ''} install
          {confirmInfo?.version ? `(${confirmInfo.version})` : ''} from the agent home, including
          its `bin` links. Your workspace files are untouched. This cannot be undone.
        </AlertDialog.Description>
      </AlertDialog.Header>
      <AlertDialog.Footer>
        <AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
        <AlertDialog.Action variant="destructive" onclick={() => void confirmUninstall()}>
          Uninstall
        </AlertDialog.Action>
      </AlertDialog.Footer>
    </AlertDialog.Content>
  </AlertDialog.Root>
</div>
