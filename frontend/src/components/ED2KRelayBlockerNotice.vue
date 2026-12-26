<script setup lang="ts">
import { IconLockOpen } from '@tabler/icons-vue'
import type { ED2KRelayBlocker } from '../types/ed2kRelay'
import { canDismissBlocker, relaySourceLabel } from '../utils/ed2kRelay'

defineProps<{
  blocker: ED2KRelayBlocker
  currentJobId?: string
  busy: boolean
  action: string
}>()
const emit = defineEmits<{ unlock: [event: MouseEvent] }>()
</script>

<template>
  <div class="mt-1 flex min-w-0 flex-wrap items-center gap-2 rounded-lg bg-status-warning-surface px-3 py-2 text-xs leading-5">
    <div class="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]">
      <p class="font-medium text-status-warning">旧任务阻塞（{{ relaySourceLabel(blocker.sourceModule) }}）{{ blocker.name }}</p>
      <p class="text-content-secondary">
        目标目录：{{ blocker.primaryTargetPath || '未记录' }}
        <template v-if="blocker.executorAccountName">，执行账号：{{ blocker.executorAccountName }}</template>
      </p>
      <p class="text-status-warning">{{ blocker.message || '请先核对旧中转任务。' }}</p>
    </div>
    <button v-if="canDismissBlocker(blocker, currentJobId)" type="button" :aria-disabled="busy" aria-haspopup="dialog"
      class="inline-flex min-h-9 items-center gap-1 rounded-lg border border-line-default bg-surface-card px-2 font-medium text-content-primary hover:bg-surface-hover aria-disabled:cursor-wait aria-disabled:opacity-50"
      @click="!busy && emit('unlock', $event)">
      <IconLockOpen :size="15" aria-hidden="true" />{{ action }}
    </button>
  </div>
</template>
