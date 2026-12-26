<script setup lang="ts">
import ED2KRelayBlockerNotice from '../ED2KRelayBlockerNotice.vue'
import type { ED2KRelayBlocker } from '../../types/ed2kRelay'
import type { ED2KShareBatchItem } from '../../types/ed2kShare'
import { ed2kShareItemStatusLabel, ed2kShareItemStatusTone, ed2kSize } from '../../utils/ed2kShare'

defineProps<{ items: readonly ED2KShareBatchItem[]; busy: boolean }>()
const emit = defineEmits<{ unlock: [blocker: ED2KRelayBlocker] }>()

const statusTextClass: Partial<Record<ReturnType<typeof ed2kShareItemStatusTone>, string>> = {
  danger: 'font-medium text-status-danger',
  info: 'text-action-link',
  warning: 'font-medium text-status-warning',
}
</script>

<template>
  <ul aria-label="文件条目" class="divide-y divide-line-default text-xs leading-5">
    <li v-for="item in items" :key="item.id" class="flex flex-wrap items-start gap-x-3 gap-y-0.5 py-1.5">
      <div class="min-w-0 grow basis-32">
        <p class="break-words [overflow-wrap:anywhere] text-content-primary">{{ item.name }}</p>
        <p v-if="item.message && item.message !== item.blocker?.message" class="break-words [overflow-wrap:anywhere] text-content-secondary">
          {{ item.message }}
        </p>
      </div>
      <ED2KRelayBlockerNotice v-if="item.blocker" class="order-last basis-full"
        :blocker="item.blocker" :current-job-id="item.relayJobId" :busy="busy"
        action="清理旧阻塞并重试" @unlock="emit('unlock', item.blocker)" />
      <div class="ml-auto flex shrink-0 items-baseline gap-3 text-content-secondary">
        <span class="tabular-nums">{{ ed2kSize(item.size) }}</span>
        <span
          class="min-w-[3.5em] text-right"
          :class="statusTextClass[ed2kShareItemStatusTone(item.status)]"
        >
          {{ ed2kShareItemStatusLabel(item.status) }}
        </span>
      </div>
    </li>
  </ul>
</template>
