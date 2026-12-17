<script lang="ts">
  import { terminals } from '#lib/state/terminals.svelte.js';

  let { sessionId }: { sessionId: string } = $props();

  function attach(node: HTMLElement, id: string) {
    terminals.claimHost(id, node);
    return {
      destroy() {
        terminals.releaseHost(id, node);
      },
    };
  }
</script>

<div class="absolute inset-0" use:attach={sessionId}></div>
