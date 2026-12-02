<script setup lang="ts">
/** Site-wide "include Tor nodes" switch, see useIncludeTor. */
defineProps<{
  /** onion nodes in the snapshot on screen; omit where there is no single snapshot */
  count?: number
  align?: 'left' | 'right'
}>()
const { includeTor } = useIncludeTor()
const TIP =
  'Nodes reached over Tor (.onion addresses). Left out by default because a node that listens on both an IP address and an onion address is counted twice: the two cannot be linked. Tor nodes have no location or hosting provider.'
</script>

<template>
  <span class="tor">
    <label>
      <input v-model="includeTor" type="checkbox" />
      <span v-if="count == null">Include Tor nodes</span>
      <span v-else>Include {{ fmtInt(count) }} Tor {{ count === 1 ? 'node' : 'nodes' }}</span>
    </label>
    <InfoTip :align="align ?? 'left'" label="About Tor nodes" :text="TIP" />
  </span>
</template>

<style scoped>
.tor { display: inline-flex; align-items: center; font-size: 0.9rem; color: var(--ink-2); }
label { display: inline-flex; align-items: center; gap: 7px; cursor: pointer; }
input { width: 15px; height: 15px; margin: 0; accent-color: var(--accent); cursor: pointer; }
</style>
