<script setup lang="ts">
import P115ActionDialog from './P115ActionDialog.vue'

defineProps<{ action: string; busy: boolean }>()
const emit = defineEmits<{ close: []; confirm: [] }>()
</script>

<template>
  <P115ActionDialog :title="'确认' + action" :busy="busy" @close="emit('close')">
    <div class="space-y-2 [overflow-wrap:anywhere]">
      <slot />
    </div>
    <template #footer>
      <button type="button" class="rounded-lg border border-line-default px-3 py-2 text-sm hover:bg-surface-hover disabled:opacity-50"
        :disabled="busy" @click="emit('close')">取消</button>
      <button type="button" class="rounded-lg bg-status-danger-surface px-3 py-2 text-sm font-medium text-status-danger disabled:opacity-50"
        :disabled="busy" :aria-busy="busy" @click="emit('confirm')">{{ busy ? '处理中…' : action }}</button>
    </template>
  </P115ActionDialog>
</template>
