<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, useId } from 'vue'
import { IconAlertTriangle } from '@tabler/icons-vue'
import ConfirmCard from './ConfirmCard.vue'
import { useToast } from '../composables/useToast'
import { archiveForeignEmbyServer, getForeignEmbyServer, type ForeignEmbyServerSummary } from '../types/memberPlayback'

const props = defineProps<{ token: string; disabled: boolean }>()
const emit = defineEmits<{ busy: [value: boolean]; archived: [] }>()
const titleId = useId()
const toast = useToast()
const summary = ref<ForeignEmbyServerSummary>()
const trigger = ref<HTMLButtonElement>()
const confirmation = ref<InstanceType<typeof ConfirmCard>>()
const confirming = ref(false), submitting = ref(false), reading = ref(false)
const error = ref('')
const lifecycle = new AbortController()
let read: AbortController | undefined

// 独立读取提示，失败或超时不影响页面原有功能。
async function refresh() {
  if (submitting.value) return
  read?.abort()
  read = new AbortController()
  const { signal } = read
  reading.value = true
  confirming.value = false
  error.value = ''
  try {
    const result = await getForeignEmbyServer(props.token, signal)
    if (!signal.aborted) summary.value = result
  } catch {
    if (!signal.aborted) summary.value = undefined
  } finally {
    if (!signal.aborted) reading.value = false
  }
}
async function setConfirmation(open: boolean) {
  confirming.value = open
  error.value = ''
  await nextTick()
  if (open) confirmation.value?.focusCancel()
  else trigger.value?.focus()
}
async function archive() {
  const id = summary.value?.currentServerId
  if (!id || !confirming.value || props.disabled || submitting.value || reading.value) return
  submitting.value = true
  emit('busy', true)
  try {
    const result = await archiveForeignEmbyServer(props.token, lifecycle.signal, id)
    if (lifecycle.signal.aborted) return
    summary.value = result.foreignServer
    toast.success('已清理旧 Emby 本地记录，现在可以开启 302 或重新选择注册媒体库。')
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '清理失败，请刷新状态后重试。'
    return
  } finally {
    submitting.value = false
    confirming.value = false
    emit('busy', false)
  }
  emit('archived')
}
defineExpose({ refresh })
onBeforeUnmount(() => { read?.abort(); lifecycle.abort() })
</script>

<template>
  <section v-if="summary?.hasForeign" :aria-labelledby="titleId" class="foreign-notice">
    <h2 :id="titleId" class="flex items-start gap-2 text-[15px] font-semibold">
      <IconAlertTriangle class="mt-0.5 shrink-0" :size="19" aria-hidden="true" />
      检测到属于旧 Emby 服务的本地账号记录
    </h2>
    <p class="scope">切换新 Emby 前需先清理旧服务的本地账号记录，同时清理旧服务对应的追更与站内通知记录。此操作不会连接旧 Emby 删除账号，也不会删除 115 网盘文件。管理员主账号和小号池不受影响。</p>
    <ul class="flex flex-wrap gap-x-4 gap-y-1 font-medium tabular-nums">
      <li>本地成员 {{ summary.totalMembers }}</li>
      <li>子账号 {{ summary.totalChildren }}</li>
      <li v-if="summary.totalBindings && summary.totalBindings > 0">关联账号 {{ summary.totalBindings }}</li>
      <li>个人 115 绑定 {{ summary.totalPersonalDrives }}</li>
      <li v-if="summary.totalIncomplete">未完成创建 {{ summary.totalIncomplete }}</li>
      <li v-if="summary.totalInvites">邀请 {{ summary.totalInvites }}</li>
    </ul>
    <ul class="servers space-y-1 text-xs leading-5">
      <li v-for="server in summary.servers" :key="server.serverId + server.embyUrl" class="flex flex-wrap gap-x-4">
        <span>旧服务 ID：{{ server.serverId }}</span><span>{{ server.embyUrl }}</span>
        <span v-if="summary.servers.length > 1 && server.bindings">关联账号 {{ server.bindings }}</span>
      </li>
    </ul>
    <ConfirmCard v-if="confirming" ref="confirmation"
      :message="`确认清理上述旧服务的全部本地记录，并切换至 ${summary.currentUrl}（服务 ID：${summary.currentServerId}）？`"
      cancel-label="取消" :confirm-label="submitting ? '正在清理…' : '确认清理并切换'"
      :cancel-disabled="submitting" :confirm-disabled="disabled || submitting"
      @cancel="setConfirmation(false)" @confirm="archive" />
    <button v-else ref="trigger" type="button" class="archive-trigger" :disabled="disabled || reading || !summary.currentServerId"
      @click="setConfirmation(true)">清理旧 Emby 本地记录</button>
    <p v-if="error" role="alert" class="archive-error">{{ error }}</p>
  </section>
</template>

<style scoped>
.foreign-notice {
  display: grid; gap: 10px; min-width: 0; padding: 16px; border-radius: 16px;
  background: rgb(var(--status-warning-surface)); color: rgb(var(--status-warning));
  border: 1px solid rgb(var(--status-warning) / .22);
  font-size: 14px; line-height: 1.6; overflow-wrap: anywhere;
}
.scope { color: rgb(var(--content-primary)); }
.servers { color: rgb(var(--content-secondary)); }
.archive-trigger {
  justify-self: start; min-height: 44px; padding: 8px 14px; border-radius: 10px;
  border: 1px solid rgb(var(--status-warning) / .38); font-weight: 500;
}
.archive-trigger:hover:not(:disabled) { background: rgb(var(--status-warning) / .08); }
.archive-trigger:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }
.archive-trigger:disabled { cursor: default; opacity: .55; }
.archive-error { color: rgb(var(--status-danger)); }
</style>
