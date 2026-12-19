<script lang="ts">
  import { untrack } from 'svelte';
  import { toast } from 'svelte-sonner';
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { Textarea } from '#lib/components/ui/textarea/index.js';
  import ArrowDownIcon from '@lucide/svelte/icons/arrow-down';
  import ArrowDownToLineIcon from '@lucide/svelte/icons/arrow-down-to-line';
  import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
  import ArrowUpFromLineIcon from '@lucide/svelte/icons/arrow-up-from-line';
  import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
  import GitBranchIcon from '@lucide/svelte/icons/git-branch';
  import GitCommitHorizontalIcon from '@lucide/svelte/icons/git-commit-horizontal';
  import MinusIcon from '@lucide/svelte/icons/minus';
  import PlusIcon from '@lucide/svelte/icons/plus';
  import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
  import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
  import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
  import {
    commitGit,
    discardGitPaths,
    getGitCommit,
    getGitCommits,
    getGitStatus,
    pullGit,
    pushGit,
    stageGitPaths,
    unstageGitPaths,
    type GitCommitChange,
    type GitCommitDetail,
    type GitCommitSummary,
    type GitFileStatus,
    type GitStatus,
  } from '#lib/api.js';
  import { baseName } from '#lib/fileKind.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  let { active }: { active: boolean } = $props();

  let status = $state<GitStatus | null>(null);
  let loadingFirst = $state(true);
  let refreshing = $state(false);
  let loadError = $state('');
  let actionError = $state('');
  let busy = $state<string | null>(null);
  let commitMessage = $state('');
  let pendingDiscard = $state<GitFileStatus[] | null>(null);
  let stagedExpanded = $state(true);
  let changesExpanded = $state(true);
  let historyExpanded = $state(true);
  let commits = $state<GitCommitSummary[]>([]);
  let historyHasMore = $state(false);
  let historyLoaded = $state(false);
  let historyLoading = $state(false);
  let historyLoadingMore = $state(false);
  let historyError = $state('');
  let historyForOID = '';
  let historySeq = 0;
  let selectedCommitOid = $state<string | null>(null);
  let selectedCommitSummary = $state<GitCommitSummary | null>(null);
  let commitDetail = $state<GitCommitDetail | null>(null);
  let commitDetailLoading = $state(false);
  let commitDetailError = $state('');
  let commitDetailSeq = 0;
  let loadedOnce = false;
  let destroyed = false;
  let lastWorkspaceDir = '';

  const HISTORY_PAGE_SIZE = 20;

  const stagedFiles = $derived((status?.files ?? []).filter((f) => f.staged));
  const unstagedFiles = $derived((status?.files ?? []).filter((f) => f.unstaged));
  const branchLabel = $derived.by(() => {
    if (!status) return '';
    if (status.branch === '(detached)') return status.oid ? status.oid.slice(0, 7) : 'HEAD';
    return status.branch || 'HEAD';
  });
  const discardHasUntracked = $derived(
    !!pendingDiscard?.some((f) => f.index_status === '.' && f.worktree_status === '?'),
  );

  $effect(() => {
    const dir = workspaceStore.dir;
    if (!lastWorkspaceDir) {
      lastWorkspaceDir = dir;
    } else if (dir && dir !== lastWorkspaceDir) {
      lastWorkspaceDir = dir;
      status = null;
      loadError = '';
      actionError = '';
      commitMessage = '';
      resetHistory();
      loadedOnce = false;
      loadingFirst = true;
    }
    if (!active) return;
    if (!loadedOnce) {
      loadedOnce = true;
      loadingFirst = true;
    }
    void untrack(() => refresh());
    const timer = setInterval(() => {
      if (!busy && !pendingDiscard) void untrack(() => refresh(true));
    }, 3000);
    return () => clearInterval(timer);
  });

  $effect(() => {
    return () => {
      destroyed = true;
      historySeq += 1;
      commitDetailSeq += 1;
    };
  });

  function clearCommitSelection() {
    commitDetailSeq += 1;
    selectedCommitOid = null;
    selectedCommitSummary = null;
    commitDetail = null;
    commitDetailLoading = false;
    commitDetailError = '';
  }

  function resetHistory() {
    historySeq += 1;
    commits = [];
    historyHasMore = false;
    historyLoaded = false;
    historyLoading = false;
    historyLoadingMore = false;
    historyError = '';
    historyForOID = '';
    clearCommitSelection();
  }

  async function refresh(silent = false) {
    if (destroyed || busy) return;
    const requestDir = workspaceStore.dir;
    if (!silent) refreshing = true;
    try {
      const next = await getGitStatus();
      if (destroyed || workspaceStore.dir !== requestDir) return;
      status = next;
      loadError = '';
      if (!silent) actionError = '';
      if (next.is_repo) {
        const oid = next.oid ?? '';
        if (historyExpanded && ((!historyLoaded && !historyLoading) || historyForOID !== oid)) {
          void loadHistory(true);
        }
      } else if (historyLoaded) {
        resetHistory();
      }
    } catch (err) {
      if (destroyed || workspaceStore.dir !== requestDir) return;
      const message = err instanceof Error ? err.message : String(err);
      if (!status) loadError = message;
      else if (!silent) actionError = message;
    } finally {
      loadingFirst = false;
      if (!silent) refreshing = false;
    }
  }

  async function loadHistory(reset: boolean) {
    if (destroyed || !workspaceStore.dir) return;
    if (
      !reset &&
      (historyLoading || historyLoadingMore || !historyHasMore || !historyLoaded)
    ) {
      return;
    }
    const requestDir = workspaceStore.dir;
    const requestOID = status?.oid ?? '';
    const seq = ++historySeq;
    if (reset) {
      historyLoading = true;
      historyLoadingMore = false;
      historyForOID = requestOID;
    } else {
      historyLoadingMore = true;
    }
    historyError = '';
    try {
      const skip = reset ? 0 : commits.length;
      const page = await getGitCommits(skip, HISTORY_PAGE_SIZE);
      if (destroyed || seq !== historySeq || workspaceStore.dir !== requestDir) return;
      if (reset) {
        commits = page.commits;
        if (selectedCommitOid && !page.commits.some((c) => c.oid === selectedCommitOid)) {
          clearCommitSelection();
        }
      } else {
        const seen = new Set(commits.map((c) => c.oid));
        commits = [...commits, ...page.commits.filter((c) => !seen.has(c.oid))];
      }
      historyHasMore = page.has_more;
    } catch (err) {
      if (destroyed || seq !== historySeq || workspaceStore.dir !== requestDir) return;
      historyError = err instanceof Error ? err.message : String(err);
    } finally {
      if (seq === historySeq) {
        if (reset) historyLoaded = true;
        historyLoading = false;
        historyLoadingMore = false;
      }
    }
  }

  function toggleHistory() {
    historyExpanded = !historyExpanded;
    const oid = status?.oid ?? '';
    if (
      historyExpanded &&
      (!historyLoaded || historyForOID !== oid) &&
      !(historyLoading && historyForOID === oid)
    ) {
      void loadHistory(true);
    }
  }

  function onHistoryScroll(event: Event) {
    const el = event.currentTarget as HTMLDivElement;
    if (el.scrollHeight - el.scrollTop - el.clientHeight <= 80) {
      void loadHistory(false);
    }
  }

  async function loadCommitDetail(commit: GitCommitSummary) {
    commitDetail = null;
    commitDetailError = '';
    commitDetailLoading = true;
    const seq = ++commitDetailSeq;
    const requestDir = workspaceStore.dir;
    try {
      const detail = await getGitCommit(commit.oid);
      if (destroyed || seq !== commitDetailSeq || workspaceStore.dir !== requestDir) return;
      commitDetail = detail;
    } catch (err) {
      if (destroyed || seq !== commitDetailSeq || workspaceStore.dir !== requestDir) return;
      commitDetailError = err instanceof Error ? err.message : String(err);
    } finally {
      if (seq === commitDetailSeq) commitDetailLoading = false;
    }
  }

  async function selectCommit(commit: GitCommitSummary) {
    if (selectedCommitOid === commit.oid) {
      clearCommitSelection();
      return;
    }
    selectedCommitOid = commit.oid;
    selectedCommitSummary = commit;
    await loadCommitDetail(commit);
  }

  function retryCommitDetail() {
    if (selectedCommitSummary) void loadCommitDetail(selectedCommitSummary);
  }

  function openCommitDiff(change: GitCommitChange) {
    if (!selectedCommitOid) return;
    workbench.openGitDiff(change.path, false, change.orig_path ?? '', selectedCommitOid);
  }

  function commitStatusClass(status: string): string {
    switch (status) {
      case 'A':
        return 'text-emerald-500';
      case 'D':
        return 'text-destructive';
      case 'R':
      case 'C':
        return 'text-sky-400';
      default:
        return 'text-amber-500';
    }
  }

  function formatCommitDate(iso: string): string {
    if (!iso) return '';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return '';
    return date.toLocaleDateString(undefined, {
      month: 'short',
      day: 'numeric',
      year: 'numeric',
    });
  }

  async function runAction(
    name: string,
    action: () => Promise<unknown>,
    successToast?: string,
  ): Promise<boolean> {
    if (busy) return false;
    busy = name;
    actionError = '';
    let ok = false;
    try {
      await action();
      ok = true;
      if (successToast) toast.success(successToast);
    } catch (err) {
      actionError = err instanceof Error ? err.message : String(err);
    } finally {
      busy = null;
      if (!destroyed) {
        await refresh(true);
        workbench.reloadGitDiffs();
        void workbench.checkExternalChanges();
      }
    }
    return ok;
  }

  async function commit() {
    const message = commitMessage.trim();
    if (!message || busy || stagedFiles.length === 0) return;
    if (await runAction('commit', () => commitGit(message), 'Committed')) {
      commitMessage = '';
    }
  }

  function onCommitKeydown(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
      event.preventDefault();
      void commit();
    }
  }

  function openDiff(file: GitFileStatus, staged: boolean) {
    workbench.openGitDiff(file.path, staged, file.orig_path ?? '');
  }

  function statusCode(file: GitFileStatus, staged: boolean): string {
    if (file.conflict) return '!';
    return staged ? file.index_status : file.worktree_status;
  }

  function statusLetter(file: GitFileStatus, staged: boolean): string {
    const code = statusCode(file, staged);
    if (code === '?') return 'U';
    if (code === '.') return 'M';
    return code;
  }

  function statusClass(file: GitFileStatus, staged: boolean): string {
    const code = statusCode(file, staged);
    switch (code) {
      case 'A':
      case '?':
        return 'text-emerald-500';
      case 'D':
      case '!':
      case 'U':
        return 'text-destructive';
      case 'R':
      case 'C':
        return 'text-sky-400';
      default:
        return 'text-amber-500';
    }
  }

  function dirOf(filePath: string): string {
    const idx = filePath.lastIndexOf('/');
    return idx > 0 ? filePath.slice(0, idx) : '';
  }

  function requestDiscard(file: GitFileStatus) {
    if (file.conflict) return;
    pendingDiscard = [file];
  }

  async function confirmDiscard() {
    const files = pendingDiscard;
    pendingDiscard = null;
    if (!files || files.length === 0) return;
    await runAction(
      'discard',
      () => discardGitPaths(files.map((f) => f.path)),
      'Changes discarded',
    );
  }
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="flex shrink-0 items-center gap-0.5 border-b border-border/70 px-2 py-1.5">
    <div class="flex min-w-0 flex-1 items-center gap-1 text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
      <span class="truncate">Source Control</span>
    </div>
    <Button
      size="icon-xs"
      variant="ghost"
      aria-label="Refresh source control"
      title="Refresh"
      disabled={refreshing || !!busy}
      onclick={() => void refresh()}
    >
      {#if refreshing}
        <Spinner />
      {:else}
        <RefreshCwIcon />
      {/if}
    </Button>
  </div>

  {#if loadingFirst}
    <div class="flex items-center gap-2 px-2 py-3 text-xs text-muted-foreground">
      <Spinner />
      Loading git status…
    </div>
  {:else if loadError}
    <div class="p-2">
      <Alert variant="destructive" class="px-2.5 py-2">
        <AlertTitle class="text-xs">Source control unavailable</AlertTitle>
        <AlertDescription class="text-[11px]">
          <span class="break-words">{loadError}</span>
          <button
            type="button"
            class="ml-2 underline underline-offset-2 hover:text-foreground"
            onclick={() => void refresh()}>Retry</button
          >
        </AlertDescription>
      </Alert>
    </div>
  {:else if !status?.is_repo}
    <Empty.Root class="p-4">
      <Empty.Header>
        <Empty.Media variant="icon">
          <GitBranchIcon />
        </Empty.Media>
        <Empty.Title>Not a git repository</Empty.Title>
        <Empty.Description>
          The workspace folder is not inside a git repository. Initialize one in the terminal to
          manage changes here.
        </Empty.Description>
      </Empty.Header>
    </Empty.Root>
  {:else if status}
    <div
      class="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-border/50 px-2.5 py-1.5 text-[11px] text-muted-foreground"
    >
      <GitBranchIcon class="size-3.5 shrink-0" />
      <span
        class="min-w-0 flex-1 truncate font-mono text-foreground"
        title={status.upstream ? `${status.branch} → ${status.upstream}` : status.branch}
      >
        {branchLabel}
      </span>
      {#if status.behind > 0}
        <span class="flex shrink-0 items-center gap-0.5" title="{status.behind} commit(s) behind upstream">
          <ArrowDownIcon class="size-3" />{status.behind}
        </span>
      {/if}
      {#if status.ahead > 0}
        <span class="flex shrink-0 items-center gap-0.5" title="{status.ahead} commit(s) ahead of upstream">
          <ArrowUpIcon class="size-3" />{status.ahead}
        </span>
      {/if}
      <Button
        size="icon-xs"
        variant="ghost"
        aria-label="Pull"
        title="Pull"
        disabled={!!busy}
        onclick={() => void runAction('pull', pullGit, 'Pulled')}
      >
        {#if busy === 'pull'}
          <Spinner />
        {:else}
          <ArrowDownToLineIcon />
        {/if}
      </Button>
      <Button
        size="icon-xs"
        variant="ghost"
        aria-label="Push"
        title="Push"
        disabled={!!busy}
        onclick={() => void runAction('push', pushGit, 'Pushed')}
      >
        {#if busy === 'push'}
          <Spinner />
        {:else}
          <ArrowUpFromLineIcon />
        {/if}
      </Button>
    </div>

    <div class="shrink-0 border-b border-border/70 p-2">
      <Textarea
        rows={3}
        class="min-h-20 resize-y text-xs"
        placeholder="Commit message (Ctrl+Enter to commit)"
        aria-label="Commit message"
        bind:value={commitMessage}
        onkeydown={onCommitKeydown}
      />
      <div class="mt-1.5 flex items-center gap-2">
        <Button
          size="sm"
          class="w-full"
          disabled={!commitMessage.trim() || stagedFiles.length === 0 || !!busy}
          onclick={() => void commit()}
        >
          {#if busy === 'commit'}
            <Spinner data-icon="inline-start" />
          {/if}
          Commit{stagedFiles.length > 0 ? ` (${stagedFiles.length})` : ''}
        </Button>
      </div>
    </div>

    {#if actionError}
      <div class="shrink-0 p-2">
        <Alert variant="destructive" class="px-2.5 py-2">
          <TriangleAlertIcon />
          <AlertTitle class="text-xs">Git action failed</AlertTitle>
          <AlertDescription class="text-[11px]">
            <span class="break-words whitespace-pre-wrap">{actionError}</span>
            <button
              type="button"
              class="ml-2 underline underline-offset-2 hover:text-foreground"
              onclick={() => (actionError = '')}>Dismiss</button
            >
          </AlertDescription>
        </Alert>
      </div>
    {/if}

    <div class="min-h-0 flex-1 overflow-y-auto px-1 py-1">
      {#if stagedFiles.length === 0 && unstagedFiles.length === 0}
        <p class="px-2 py-4 text-center text-[11px] text-muted-foreground">No changes.</p>
      {/if}

      {#if stagedFiles.length > 0}
        <div class="mb-1">
          <div class="flex h-8 items-center gap-1 px-1.5 md:h-7">
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-1 rounded-sm py-0.5 text-left text-[11px] font-semibold uppercase tracking-wider text-muted-foreground outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
              aria-expanded={stagedExpanded}
              aria-controls="git-staged-list"
              onclick={() => (stagedExpanded = !stagedExpanded)}
            >
              <ChevronDownIcon
                class="size-3.5 shrink-0 transition-transform {stagedExpanded ? '' : '-rotate-90'}"
              />
              <span class="truncate">Staged Changes</span>
            </button>
            <Badge variant="secondary" class="px-1.5 py-0 text-[10px]">{stagedFiles.length}</Badge>
            <Button
              size="icon-xs"
              variant="ghost"
              title="Unstage all"
              aria-label="Unstage all"
              disabled={!!busy}
              onclick={() =>
                void runAction('unstage', () =>
                  unstageGitPaths(stagedFiles.map((f) => f.path)),
                )}
            >
              <MinusIcon />
            </Button>
          </div>
          {#if stagedExpanded}
            <div id="git-staged-list">
              {#each stagedFiles as file (file.path)}
                <div class="group/row flex h-9 items-center gap-1 rounded-md pr-1 hover:bg-muted/50 md:h-7">
                  <button
                    type="button"
                    class="flex h-full min-w-0 flex-1 items-center gap-1.5 px-1.5 text-left text-xs outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
                    title={file.path}
                    onclick={() => openDiff(file, true)}
                  >
                    <span
                      class="w-3 shrink-0 text-center font-mono text-[10px] font-semibold {statusClass(
                        file,
                        true,
                      )}"
                    >
                      {statusLetter(file, true)}
                    </span>
                    <span class="min-w-0 flex-1 truncate">{baseName(file.path)}</span>
                    {#if dirOf(file.path)}
                      <span
                        class="hidden min-w-0 max-w-[45%] truncate text-[10px] text-muted-foreground sm:inline"
                      >
                        {dirOf(file.path)}
                      </span>
                    {/if}
                  </button>
                  <Button
                    size="icon-xs"
                    variant="ghost"
                    class="opacity-100 focus-visible:opacity-100 md:opacity-0 md:group-hover/row:opacity-100"
                    title="Unstage"
                    aria-label="Unstage {file.path}"
                    disabled={!!busy}
                    onclick={() =>
                      void runAction('unstage', () => unstageGitPaths([file.path]))}
                  >
                    <MinusIcon />
                  </Button>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      {/if}

      {#if unstagedFiles.length > 0}
        <div class="mb-1">
          <div class="flex h-8 items-center gap-1 px-1.5 md:h-7">
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-1 rounded-sm py-0.5 text-left text-[11px] font-semibold uppercase tracking-wider text-muted-foreground outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
              aria-expanded={changesExpanded}
              aria-controls="git-changes-list"
              onclick={() => (changesExpanded = !changesExpanded)}
            >
              <ChevronDownIcon
                class="size-3.5 shrink-0 transition-transform {changesExpanded
                  ? ''
                  : '-rotate-90'}"
              />
              <span class="truncate">Changes</span>
            </button>
            <Badge variant="secondary" class="px-1.5 py-0 text-[10px]">{unstagedFiles.length}</Badge>
            <Button
              size="icon-xs"
              variant="ghost"
              title="Stage all changes"
              aria-label="Stage all changes"
              disabled={!!busy}
              onclick={() =>
                void runAction('stage', () =>
                  stageGitPaths(unstagedFiles.map((f) => f.path)),
                )}
            >
              <PlusIcon />
            </Button>
          </div>
          {#if changesExpanded}
            <div id="git-changes-list">
              {#each unstagedFiles as file (file.path)}
                <div class="group/row flex h-9 items-center gap-1 rounded-md pr-1 hover:bg-muted/50 md:h-7">
                  <button
                    type="button"
                    class="flex h-full min-w-0 flex-1 items-center gap-1.5 px-1.5 text-left text-xs outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
                    title={file.path}
                    onclick={() => openDiff(file, false)}
                  >
                    <span
                      class="w-3 shrink-0 text-center font-mono text-[10px] font-semibold {statusClass(
                        file,
                        false,
                      )}"
                    >
                      {statusLetter(file, false)}
                    </span>
                    <span class="min-w-0 flex-1 truncate">{baseName(file.path)}</span>
                    {#if dirOf(file.path)}
                      <span
                        class="hidden min-w-0 max-w-[45%] truncate text-[10px] text-muted-foreground sm:inline"
                      >
                        {dirOf(file.path)}
                      </span>
                    {/if}
                  </button>
                  {#if !file.conflict}
                    <Button
                      size="icon-xs"
                      variant="ghost"
                      class="opacity-100 focus-visible:opacity-100 md:opacity-0 md:group-hover/row:opacity-100"
                      title="Discard changes"
                      aria-label="Discard changes to {file.path}"
                      disabled={!!busy}
                      onclick={() => requestDiscard(file)}
                    >
                      <RotateCcwIcon />
                    </Button>
                  {/if}
                  <Button
                    size="icon-xs"
                    variant="ghost"
                    class="opacity-100 focus-visible:opacity-100 md:opacity-0 md:group-hover/row:opacity-100"
                    title="Stage"
                    aria-label="Stage {file.path}"
                    disabled={!!busy}
                    onclick={() =>
                      void runAction('stage', () => stageGitPaths([file.path]))}
                  >
                    <PlusIcon />
                  </Button>
                </div>
              {/each}
            </div>
          {/if}
        </div>
      {/if}

      <div class="mb-1">
        <div class="flex h-8 items-center gap-1 px-1.5 md:h-7">
          <button
            type="button"
            class="flex min-w-0 flex-1 items-center gap-1 rounded-sm py-0.5 text-left text-[11px] font-semibold uppercase tracking-wider text-muted-foreground outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
            aria-expanded={historyExpanded}
            aria-controls="git-history-list"
            onclick={toggleHistory}
          >
            <ChevronDownIcon
              class="size-3.5 shrink-0 transition-transform {historyExpanded
                ? ''
                : '-rotate-90'}"
            />
            <span class="truncate">History</span>
          </button>
          {#if historyLoading && !historyLoadingMore}
            <Spinner class="size-3.5 text-muted-foreground" />
          {/if}
        </div>
        {#if historyExpanded}
          <div
            id="git-history-list"
            class="max-h-80 overflow-y-auto rounded-md border border-border/60 bg-background/40 p-1"
            aria-label="Commit history"
            onscroll={onHistoryScroll}
          >
            {#if historyLoading && commits.length === 0}
              <div class="flex items-center gap-2 px-2 py-4 text-xs text-muted-foreground">
                <Spinner />
                Loading commits…
              </div>
            {:else if historyError && commits.length === 0}
              <div class="px-2 py-3 text-[11px] text-destructive" role="alert">
                <p class="break-words">{historyError}</p>
                <button
                  type="button"
                  class="mt-1 underline underline-offset-2 hover:text-foreground"
                  onclick={() => void loadHistory(true)}>Retry</button
                >
              </div>
            {:else if commits.length === 0}
              <p class="px-2 py-4 text-center text-[11px] text-muted-foreground">No commits yet.</p>
            {:else}
              {#each commits as commit (commit.oid)}
                {@const selected = selectedCommitOid === commit.oid}
                <div class="mb-0.5 last:mb-0">
                  <button
                    type="button"
                    class="flex w-full items-start gap-1.5 rounded-md px-1.5 py-1.5 text-left outline-none hover:bg-muted/50 focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring {selected
                      ? 'bg-accent/70'
                      : ''}"
                    aria-expanded={selected}
                    title="{commit.short_oid} {commit.subject}"
                    onclick={() => void selectCommit(commit)}
                  >
                    <GitCommitHorizontalIcon
                      class="mt-0.5 size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span class="min-w-0 flex-1">
                      <span class="block truncate text-xs text-foreground/90">
                        {commit.subject || '(no subject)'}
                      </span>
                      <span
                        class="mt-0.5 flex items-center gap-1.5 text-[10px] text-muted-foreground"
                      >
                        <span class="shrink-0 font-mono">{commit.short_oid}</span>
                        <span class="min-w-0 truncate">{commit.author_name}</span>
                        {#if formatCommitDate(commit.author_date)}
                          <span class="ml-auto shrink-0"
                            >{formatCommitDate(commit.author_date)}</span
                          >
                        {/if}
                      </span>
                    </span>
                  </button>
                  {#if selected}
                    <div
                      class="mb-1 ml-5 border-l border-border/70 pl-1.5"
                      aria-label="Changes in commit {commit.short_oid}"
                    >
                      {#if commitDetailLoading}
                        <div
                          class="flex items-center gap-1.5 px-1.5 py-2 text-[11px] text-muted-foreground"
                        >
                          <Spinner class="size-3" />
                          Loading changes…
                        </div>
                      {:else if commitDetailError}
                        <div class="px-1.5 py-1.5 text-[11px] text-destructive" role="alert">
                          <p class="break-words">{commitDetailError}</p>
                          <button
                            type="button"
                            class="mt-1 underline underline-offset-2 hover:text-foreground"
                            onclick={retryCommitDetail}>Retry</button
                          >
                        </div>
                      {:else if commitDetail}
                        {#if commitDetail.files.length === 0}
                          <p class="px-1.5 py-2 text-[11px] text-muted-foreground">
                            No file changes.
                          </p>
                        {:else}
                          {#each commitDetail.files as change (`${change.orig_path ?? ''}:${change.path}`)}
                            <div class="flex h-8 items-center rounded-md pr-1 hover:bg-muted/50 md:h-7">
                              <button
                                type="button"
                                class="flex h-full min-w-0 flex-1 items-center gap-1.5 px-1.5 text-left text-xs outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
                                title={change.orig_path
                                  ? `${change.orig_path} → ${change.path}`
                                  : change.path}
                                onclick={() => openCommitDiff(change)}
                              >
                                <span
                                  class="w-3 shrink-0 text-center font-mono text-[10px] font-semibold {commitStatusClass(
                                    change.status,
                                  )}"
                                >
                                  {change.status || '?'}
                                </span>
                                <span class="min-w-0 flex-1 truncate"
                                  >{baseName(change.path)}</span
                                >
                                {#if dirOf(change.path)}
                                  <span
                                    class="hidden min-w-0 max-w-[45%] truncate text-[10px] text-muted-foreground sm:inline"
                                  >
                                    {dirOf(change.path)}
                                  </span>
                                {/if}
                              </button>
                            </div>
                          {/each}
                        {/if}
                      {/if}
                    </div>
                  {/if}
                </div>
              {/each}
              {#if historyLoadingMore}
                <div
                  class="flex items-center justify-center gap-1.5 py-2 text-[11px] text-muted-foreground"
                >
                  <Spinner class="size-3" />
                  Loading more…
                </div>
              {/if}
              {#if historyError}
                <p class="px-2 py-2 text-center text-[11px] text-destructive" role="alert">
                  {historyError}
                  <button
                    type="button"
                    class="ml-1 underline underline-offset-2 hover:text-foreground"
                    onclick={() => void loadHistory(false)}>Retry</button
                  >
                </p>
              {/if}
            {/if}
          </div>
        {/if}
      </div>
    </div>
  {/if}
</div>

<AlertDialog.Root
  open={pendingDiscard !== null}
  onOpenChange={(open) => !open && (pendingDiscard = null)}
>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>
        Discard {pendingDiscard?.length === 1
          ? `changes to “${baseName(pendingDiscard[0].path)}”`
          : `${pendingDiscard?.length ?? 0} changes`}?
      </AlertDialog.Title>
      <AlertDialog.Description>
        This cannot be undone.
        {#if discardHasUntracked}
          <span class="mt-2 block font-medium text-destructive">
            Untracked files will be deleted.
          </span>
        {/if}
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
      <AlertDialog.Action
        class="bg-destructive text-primary-foreground hover:bg-destructive/90"
        onclick={() => void confirmDiscard()}>Discard</AlertDialog.Action
      >
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
