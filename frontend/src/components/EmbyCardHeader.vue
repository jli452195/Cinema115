<script setup lang="ts">
defineProps<{
  name: string; tag: string; title?: string; primary?: boolean
  listening?: boolean; port?: number; error?: string; pending?: string
}>()
</script>

<template>
  <header class="proxy-server-head">
    <h3 class="truncate" :title="name">{{ name }}</h3>
    <span class="role-tag truncate" :title="title || tag">{{ tag }}</span>
    <span :id="primary ? 'proxy-runtime-status' : undefined" role="status" class="proxy-state"
      :data-tone="pending ? undefined : error ? 'danger' : listening ? 'success' : undefined">
      <template v-if="pending">{{ pending }}</template>
      <template v-else-if="error">运行异常</template>
      <template v-else-if="listening">监听 <span class="font-mono">:{{ port }}</span></template>
      <template v-else>已停止</template>
    </span>
  </header>
</template>
