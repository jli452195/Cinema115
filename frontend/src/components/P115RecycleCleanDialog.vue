<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watchEffect } from 'vue'
import { runRecycleClean, saveRecycleClean } from '../lib/p115-api'
import type { P115Account, P115RecycleCleanView } from '../types/p115Accounts'
import { cronPresets, validateCron } from '../utils/cron'
import { checkTime, recycleCleanIssue } from '../utils/p115Overview'
import P115ActionDialog from './P115ActionDialog.vue'
import SettingSwitch from './SettingSwitch.vue'

const props = defineProps<{ token: string; account: P115Account; accountName: string; loggedIn: boolean }>()
const emit = defineEmits<{ close: []; changed: []; saved: []; stale: [message: string] }>()
// 打开时固定请求目标和版本，禁止将当前编辑内容应用到新凭据。
const { id, revision, recycleClean } = props.account
const recycleRevision = recycleClean?.revision ?? 0
const status = ref(recycleClean)
const loggedIn = computed(() => props.loggedIn && !(status.value?.paused && status.value.lastStatus === 'invalid_login'))
const enabled = ref(recycleClean?.enabled ?? false)
const cron = ref(recycleClean?.cron || '30 3 * * *')
const password = ref(''), clearPassword = ref(false)
const passwordChanged = computed(() => !!password.value || clearPassword.value)
const confirming = ref(false), busy = ref(false), error = ref('')
const runButton = ref<HTMLButtonElement>(), cancelRun = ref<HTMLButtonElement>()
const formID = useId(), previewID = useId()
const lifecycle = new AbortController()
onBeforeUnmount(() => lifecycle.abort())

const now = ref(new Date())
const timezone = computed(() => status.value?.timezone || recycleClean?.timezone)
const serverNext = computed(() => {
  const view = status.value
  if (!view?.nextRunAt || cron.value.trim() !== view.cron?.trim()) return ''
  // 后端按服务端时区输出 RFC 3339，直接保留其中的日期和时分，避免转换为浏览器时区。
  return view.nextRunAt.slice(0, 16).replace(/-/g, '/').replace('T', ' ')
})
const preview = computed(() => serverNext.value ? { error: '', next: null } : validateCron(cron.value, now.value))
watchEffect(onCleanup => {
  const next = preview.value.next
  if (!next) return
  const timer = setTimeout(() => { now.value = new Date() }, Math.min(next.getTime() - Date.now(), 86400000))
  onCleanup(() => clearTimeout(timer))
})
const canSave = computed(() => props.account.configured && !busy.value && !confirming.value && !preview.value.error && (!enabled.value || loggedIn.value))
const canRun = computed(() => !busy.value && loggedIn.value && !passwordChanged.value)
const lastResult = computed(() => status.value?.lastMessage || (status.value?.lastStatus === 'ok' ? '已清空' : recycleCleanIssue(status.value)))

async function confirmRun(value: boolean) {
  confirming.value = value
  await nextTick()
  if (value) cancelRun.value?.focus()
  else runButton.value?.focus()
}

async function submit(action: 'save' | 'run') {
  if (action === 'save' ? !canSave.value : !confirming.value || !canRun.value) return
  busy.value = true
  error.value = ''
  const signal = AbortSignal.any([lifecycle.signal, AbortSignal.timeout(35000)])
  try {
    if (action === 'save') {
      const credentials = clearPassword.value ? { clearPassword: true as const } : password.value ? { password: password.value } : {}
      await saveRecycleClean(props.token, id, { revision, recycleRevision, enabled: enabled.value, cron: cron.value.trim(), ...credentials }, signal)
      if (!lifecycle.signal.aborted) emit('saved')
    } else {
      const data = await runRecycleClean(props.token, id, revision, signal)
      if (lifecycle.signal.aborted) return
      status.value = data.recycleClean
      emit('changed')
    }
  } catch (reason) {
    if (lifecycle.signal.aborted) return
    const failure = reason as { status?: number; responseData?: { code?: string; recycleClean?: P115RecycleCleanView } }
    if (failure.status === 409 && failure.responseData?.code === 'recycle_clean_busy') {
      error.value = reason instanceof Error ? reason.message : '回收站正在清空，请稍后再试'
      return
    }
    if (failure.status === 404 || failure.status === 409) {
      emit('stale', failure.status === 404 ? '该账号已不存在，正在刷新列表' : '账号配置已变更，请核对后重新操作')
      return
    }
    if (action === 'run' && failure.responseData?.recycleClean) status.value = failure.responseData.recycleClean
    if (action === 'run' && failure.status !== 401) emit('changed')
    const message = action === 'run' && !failure.status
      ? '未能确认清空结果，请刷新账号状态后核对'
      : reason instanceof Error ? reason.message : '操作失败，请重试'
    if (action !== 'run' || !failure.responseData?.recycleClean || message !== lastResult.value) error.value = message
  } finally {
    busy.value = false
    if (confirming.value && !lifecycle.signal.aborted) void confirmRun(false)
  }
}
</script>

<template>
  <P115ActionDialog :title="`回收站定时清理 · ${accountName}`" :busy="busy" layout="contained" @close="emit('close')">
    <form :id="formID" @submit.prevent="submit('save')">
      <fieldset :disabled="busy || confirming" class="min-w-0 space-y-4">
        <SettingSwitch v-model="enabled" label="开启定时清空回收站" trailing :disabled="!loggedIn && !enabled"
          :description="loggedIn ? undefined : '请先登录此账号，再开启定时清理或立即清空。'" />
        <div class="space-y-1.5">
          <label class="block font-medium">定时删除表达式
            <input v-model="cron" type="text" class="field font-mono" autocomplete="off" spellcheck="false"
              :aria-invalid="!!preview.error" :aria-describedby="previewID" />
          </label>
          <p class="hint">格式：分 时 日 月 周，例如 30 3 * * * 表示每天凌晨 3:30（最小间隔 10 分钟）。按服务端时区<template v-if="timezone">（{{ timezone }}）</template>执行。</p>
          <div class="flex flex-wrap gap-1.5">
            <button v-for="preset in cronPresets" :key="preset.cron" type="button" :aria-pressed="cron.trim() === preset.cron"
              class="rounded-md bg-surface-hover px-2 py-1 text-xs hover:text-action-link aria-pressed:bg-selection-surface aria-pressed:text-selection-content"
              @click="cron = preset.cron">{{ preset.label }}</button>
          </div>
          <p :id="previewID" aria-live="polite" class="text-xs leading-5 tabular-nums" :class="preview.error ? 'text-status-danger' : 'text-content-secondary'">
            <template v-if="serverNext">下次执行：{{ serverNext }}</template>
            <template v-else-if="preview.next">下次执行：{{ checkTime(preview.next.getTime()) }}（本地预览，保存后按服务端时区生效）</template>
            <template v-else>{{ preview.error }}</template>
          </p>
        </div>
        <div>
          <label class="block font-medium">回收站安全码（选填）
            <input v-model="password" type="password" autocomplete="new-password" :disabled="clearPassword" class="field"
              :placeholder="status?.passwordSet ? '已设置安全码，留空保持不变' : '未开启 115 安全密码可留空'" />
          </label>
          <label v-if="status?.passwordSet" class="hint mt-2 flex cursor-pointer items-center gap-2">
            <input v-model="clearPassword" type="checkbox" class="accent-action-primary" @change="password = ''" />清除已保存安全码
          </label>
          <p v-if="passwordChanged" class="mt-1 text-xs text-status-warning">请先保存安全码变更再清空</p>
        </div>
      </fieldset>
    </form>
    <div v-if="status?.lastRunAt || status?.lastMessage" role="status" class="hint space-y-1 break-words">
      <p>上次执行 <time v-if="status.lastRunAt" :datetime="status.lastRunAt">{{ checkTime(status.lastRunAt) }}</time>
        <span :class="{ 'text-status-success': status.lastStatus === 'ok', 'text-status-danger': status.lastStatus && status.lastStatus !== 'ok' }">{{ lastResult }}</span>
      </p>
      <p v-if="status.paused" class="text-status-warning">已暂停自动执行，修正后重新保存即可恢复</p>
    </div>
    <p v-if="error" role="alert" class="text-status-danger">{{ error }}</p>
    <template #footer>
      <div v-if="confirming" class="w-full space-y-2 text-sm">
        <p class="break-words text-status-danger">确定立即永久清空「{{ accountName }}」的 115 回收站？清空后不可恢复</p>
        <div class="flex justify-end gap-3">
          <button ref="cancelRun" type="button" :disabled="busy" class="action" @click="confirmRun(false)">取消</button>
          <button type="button" :disabled="!canRun" class="action bg-status-danger-surface text-status-danger" @click="submit('run')">{{ busy ? '清空中…' : '确认清空' }}</button>
        </div>
      </div>
      <div v-else class="flex w-full flex-wrap items-center justify-end gap-2">
        <button ref="runButton" type="button" :disabled="!canRun" class="action mr-auto !px-0 text-status-danger" @click="confirmRun(true)">立即清空一次</button>
        <button type="button" :disabled="busy" class="action" @click="emit('close')">取消</button>
        <button type="submit" :form="formID" :disabled="!canSave" class="action bg-action-primary text-action-on-primary hover:bg-action-primary-hover">{{ busy ? '保存中…' : '保存' }}</button>
      </div>
    </template>
  </P115ActionDialog>
</template>

<style scoped>
.field { @apply mt-1.5 block w-full rounded-lg border border-line-default bg-transparent px-3 py-2 font-normal text-content-primary focus:border-focus focus:outline-none disabled:opacity-50; }
.hint { @apply text-xs leading-5 text-content-secondary; }
.action { @apply min-h-10 rounded-lg px-3 text-sm font-medium disabled:cursor-not-allowed disabled:opacity-40; }
</style>
