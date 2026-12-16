<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { memberRequest } from '../types/memberPlayback'
import type { DynamicPoolSettings } from '../types/dynamicPool'
import P115SidePanel from './P115SidePanel.vue'
import P115ActionDialog from './P115ActionDialog.vue'
import SelectMenu from './SelectMenu.vue'
import { IconChevronDown } from '@tabler/icons-vue'

const props = defineProps<{ token: string; settings: DynamicPoolSettings }>()
const emit = defineEmits<{ close: []; saved: [settings: DynamicPoolSettings] }>()
// 抽屉独立保存草稿，避免后台刷新覆盖未提交的修改。
type RelayMode = Exclude<DynamicPoolSettings['ed2kRelayMode'], '' | undefined>
const relayModes: { value: RelayMode; label: string }[] = [
  { value: 'prefer_pool', label: '优先小号池，用完回退主账号' },
  { value: 'pool_only', label: '仅使用小号池（不回退主账号）' },
  { value: 'primary_only', label: '仅使用主账号（暂停小号中转）' },
]
const currentMode = computed(() => props.settings.ed2kRelayMode || 'prefer_pool')
const initialMode = ref(currentMode.value)
const relayMode = ref(currentMode.value)
const relayModeDirty = computed(() => relayMode.value !== initialMode.value)
const conflict = ref<RelayMode>()
const modeLabel = (value: RelayMode) => relayModes.find(mode => mode.value === value)?.label
// 未编辑策略时跟随外部刷新；已有修改则保留原比较基准，保存时核对冲突。
watch(currentMode, mode => {
  if (!relayModeDirty.value) initialMode.value = relayMode.value = mode
})
const draft = ref<DynamicPoolSettings>({ ...props.settings })
delete draft.value.ed2kRelayMode
const baseline = JSON.stringify(draft.value)
const dirty = computed(() => relayModeDirty.value || JSON.stringify(draft.value) !== baseline)
const busy = ref(false), discard = ref(false), error = ref('')
const formID = useId(), controller = new AbortController()
const form = ref<HTMLFormElement>()
type FieldKey = Exclude<keyof DynamicPoolSettings, 'notificationBotId' | 'ed2kRelayMode'>
const advanced = ref(false)
const fields: { key: FieldKey; label: string; min: number; max: number }[] = [
  { key: 'leaseMinutes', label: '播放名额保留时间（分钟）', min: 5, max: 1440 },
  { key: 'maxAttempts', label: '最多尝试账号数', min: 1, max: 3 },
  { key: 'budgetSeconds', label: '获取链接超时时间（秒）', min: 5, max: 90 },
  { key: 'cooldownSeconds', label: '故障后重试间隔（秒）', min: 5, max: 3600 },
  { key: 'uidIntervalMs', label: '单账号请求间隔（毫秒）', min: 100, max: 10000 },
  { key: 'globalIntervalMs', label: '全局请求间隔（毫秒）', min: 10, max: 1000 },
]
function close() { if (!busy.value) { if (dirty.value) discard.value = true; else emit('close') } }
async function discardChanges() { discard.value = false; await nextTick(); emit('close') }
async function save(confirmedMode?: RelayMode) {
  if (busy.value || !dirty.value) return
  conflict.value = undefined
  error.value = ''
  const invalid = form.value?.querySelector<HTMLInputElement>('input:invalid')
  if (invalid) {
    if (invalid.name !== 'maxSessions') advanced.value = true
    await nextTick()
    invalid.reportValidity()
    return
  }
  if (draft.value.globalIntervalMs > draft.value.uidIntervalMs) {
    advanced.value = true
    error.value = '全局请求间隔不能大于单账号请求间隔'
    await nextTick()
    form.value?.querySelector<HTMLInputElement>('[name="globalIntervalMs"]')?.focus()
    return
  }
  const payload = { ...draft.value }
  if (relayModeDirty.value && relayMode.value !== currentMode.value) {
    if (initialMode.value !== currentMode.value && confirmedMode !== currentMode.value) {
      conflict.value = currentMode.value
      return
    }
    payload.ed2kRelayMode = relayMode.value
  }
  busy.value = true
  try {
    const data = await memberRequest(props.token, AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]), '/pool', payload) as { settings: DynamicPoolSettings }
    if (!controller.signal.aborted) emit('saved', data.settings)
  } catch (e) { if (!controller.signal.aborted) error.value = e instanceof Error ? e.message : '保存失败，请重试' }
  finally { busy.value = false }
}
onBeforeUnmount(() => controller.abort())
</script>
<template>
  <P115SidePanel title="调度设置" description="同一 UID 的多个配置共享播放名额。" narrow :busy="busy" @close="close">
    <form :id="formID" ref="form" novalidate @submit.prevent="save()">
      <fieldset class="min-w-0" :disabled="busy">
        <label class="block text-sm font-medium">每个账号最大播放名额
          <input v-model.number="draft.maxSessions" name="maxSessions" type="number" required min="1" max="20" step="1" />
        </label>
        <p class="mt-2 text-xs leading-5 text-slate-500 dark:text-slate-400">可设置 1–20 个名额，降低上限不会中断已有播放。</p>
        <p class="mt-5 text-sm font-medium">ED2K 离线中转策略</p>
        <SelectMenu v-model="relayMode" :options="relayModes" label="ED2K 离线中转策略" class="mt-2 w-full" :disabled="busy" />
        <p class="mt-2 text-xs leading-5 text-slate-500 dark:text-slate-400">仅对开启“ED2K 中转”的健康小号生效。动态播放池不受影响，播放时不会回退主网盘。</p>
        <button type="button" class="mt-5 flex w-full items-center justify-between border-t border-slate-200 py-4 text-sm dark:border-slate-700" :aria-expanded="advanced" :aria-controls="formID + '-advanced'" @click="advanced = !advanced">高级设置<IconChevronDown :size="17" aria-hidden="true" :class="{ 'rotate-180':advanced }" /></button>
        <div v-show="advanced" :id="formID + '-advanced'" class="grid gap-4 sm:grid-cols-2">
          <label v-for="field in fields" :key="field.key" class="block min-w-0 text-xs leading-5">{{ field.label }}
            <input v-model.number="draft[field.key]" :name="field.key" :aria-label="field.label" type="number" required step="1" :min="field.min" :max="field.max" :aria-describedby="formID + '-' + field.key" />
            <small :id="formID + '-' + field.key" class="text-slate-500 dark:text-slate-400">{{ field.min }}–{{ field.max }}</small>
          </label>
        </div>
      </fieldset>
      <p v-if="error" role="alert" class="mt-4 rounded-lg bg-red-50 p-3 text-sm text-red-700 dark:bg-red-950/30 dark:text-red-300">{{ error }}</p>
    </form>
    <template #footer>
      <span class="mr-auto text-xs text-slate-500 dark:text-slate-400">{{ dirty ? '有未保存修改' : '' }}</span>
      <button type="button" :disabled="busy" class="rounded-lg border border-slate-200 px-3 py-2 text-sm disabled:opacity-40 dark:border-slate-600" @click="close">取消</button>
      <button :form="formID" type="submit" :disabled="busy || !dirty" class="rounded-lg bg-blue-600 px-4 py-2 text-sm text-white disabled:opacity-40">{{ busy ? '保存中…' : '保存' }}</button>
    </template>
  </P115SidePanel>
  <P115ActionDialog v-if="conflict" title="ED2K 中转策略已变更" @close="conflict = undefined">
    <p class="text-amber-700 dark:text-amber-300">当前策略已改为「{{ modeLabel(conflict) }}」。请核对是否要覆盖为「{{ modeLabel(relayMode) }}」。</p>
    <template #footer>
      <button class="px-3 py-2 text-sm" @click="conflict = undefined">取消</button>
      <button class="rounded-lg bg-blue-600 px-4 py-2 text-sm text-white" @click="save(conflict)">确认覆盖</button>
    </template>
  </P115ActionDialog>
  <P115ActionDialog v-if="discard" title="放弃未保存的修改？" @close="discard = false">
    <p>关闭后将保留上一次保存的设置。</p>
    <template #footer><button class="px-3 py-2 text-sm" @click="discard = false">继续编辑</button><button class="rounded-lg bg-blue-600 px-4 py-2 text-sm text-white" @click="discardChanges">放弃修改</button></template>
  </P115ActionDialog>
</template>

<style scoped>
input { display:block; width:100%; height:42px; margin-top:6px; padding-inline:12px; font-size:14px; background:transparent; border:1px solid rgb(var(--line-control)); border-radius:8px; }
</style>
