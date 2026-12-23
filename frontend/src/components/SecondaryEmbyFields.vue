<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'
import { IconChevronDown } from '@tabler/icons-vue'
import { changedEmbySettings, mergeEmbySettings, normalizeEmbyUrl } from '../lib/emby-settings'
import { secondaryEmby, type SecondaryDefaultSource, type SecondaryDraft, type SecondaryEmbyView, type SecondaryIdentity } from '../types/embySecondary'
import SelectMenu from './SelectMenu.vue'
import SettingSwitch from './SettingSwitch.vue'

const props = defineProps<{ token: string; item?: SecondaryEmbyView; occupied: number[] }>()
const emit = defineEmits<{ saved: [items: SecondaryEmbyView[], id: string] }>()
const lifecycle = new AbortController()
const advanced = ref<HTMLDetailsElement>(), mappings = ref<HTMLTextAreaElement>()
const keyId = useId(), helpId = useId()
function settings(item?: SecondaryEmbyView): SecondaryDraft {
  return {
    name: item?.name ?? '', url: normalizeEmbyUrl(item?.url ?? ''), apiKey: '',
    proxyEnabled: item?.proxyEnabled ?? false, proxyPort: item?.proxyPort ?? nextPort(),
    defaultSource: item?.defaultSource ?? 'primary', allowDownload: item?.allowDownload ?? false,
    directLinkCacheMinutes: item?.directLinkCacheMinutes ?? 9,
    refreshAfterOrganize: item?.refreshAfterOrganize ?? false, refreshPathMappings: item?.refreshPathMappings ?? '',
  }
}
function nextPort() {
  let port = 8098
  while (props.occupied.includes(port)) port++
  return port
}
const sources: { label: string; value: SecondaryDefaultSource }[] = [
  { label: '管理员主网盘', value: 'primary' },
  { label: '管理员动态共享池', value: 'assigned' },
  { label: '仅限已关联用户', value: 'deny' },
]
const initial = ref(settings(props.item)), draft = ref({ ...initial.value })
const operation = ref<'test' | 'save'>(), verified = ref<SecondaryIdentity>()
const error = ref('')
const normalized = computed(() => ({ ...draft.value, url: normalizeEmbyUrl(draft.value.url) }))
const dirty = computed(() => Object.keys(changedEmbySettings(initial.value, normalized.value)).length > 0)
const stale = ref(false)
const needsApply = computed(() => !!props.item?.error || (!!props.item?.proxyEnabled && !props.item.listening))
const conflict = computed(() => props.occupied.includes(draft.value.proxyPort))
const urlChanged = computed(() => normalized.value.url !== initial.value.url)
const keyRequired = computed(() => !props.item?.hasApiKey || urlChanged.value)
const busy = computed(() => !!operation.value)
const retainedMappings = computed(() => !draft.value.refreshAfterOrganize && !!draft.value.refreshPathMappings.trim())
const mappingError = computed(() => /路径替换|路径映射/.test(error.value))
watch([advanced, retainedMappings], ([details, retained]) => {
  if (details && retained) details.open = true
})
watch(() => [draft.value.url, draft.value.apiKey], () => { verified.value = undefined; error.value = '' })
function reset(item = props.item) {
  stale.value = false
  initial.value = settings(item)
  draft.value = { ...initial.value }
  verified.value = undefined
  error.value = ''
}
// 列表刷新和其他卡片保存都会返回新快照。换服时不能把草稿或密钥自动带到新地址。
watch(() => props.item, (item, previous) => {
  if (!item || stale.value) return
  if (!dirty.value) return reset(item)
  const latest = settings(item)
  if (latest.url !== initial.value.url || item.serverId !== previous?.serverId) {
    stale.value = true
    return
  }
  stale.value = mergeEmbySettings(initial.value, draft.value, latest)
  initial.value = latest
})
const blocked = computed(() => conflict.value || !draft.value.name || stale.value || (!!props.item && !dirty.value && !needsApply.value))
defineExpose({ dirty, busy, blocked, stale, needsApply, reset: () => reset(), save: () => submit('save') })

async function submit(action: 'test' | 'save') {
  if (busy.value || stale.value || (action === 'save' && blocked.value)) return
  const api = secondaryEmby(props.token, lifecycle.signal)
  error.value = ''
  if (!draft.value.url || (keyRequired.value && !draft.value.apiKey)) { error.value = '请填写原服务器地址和 API Key。'; return }
  try {
    const url = new URL(draft.value.url)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) throw new Error()
  } catch { error.value = '请填写不含账号密码的 HTTP 或 HTTPS 原服务器地址。'; return }
  operation.value = action
  try {
    if (action === 'test') {
      verified.value = undefined
      verified.value = await api.test(props.item?.id, normalized.value)
    } else {
      const result = await api.save(props.item?.id, normalized.value, initial.value)
      if (lifecycle.signal.aborted) return
      draft.value.apiKey = ''
      if (props.item) reset(result.secondary ?? result.secondaries.find(s => s.id === props.item?.id))
      emit('saved', result.secondaries, result.secondary?.id ?? props.item?.id ?? '')
    }
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '副 Emby 请求失败，请重试。'
  } finally { operation.value = undefined }
  if (action === 'save' && mappingError.value && advanced.value) {
    // 关闭刷新后后端仍会校验映射，确保用户能直接定位和修正错误。
    advanced.value.open = true
    await nextTick()
    mappings.value?.focus()
  }
}
onBeforeUnmount(() => { lifecycle.abort(); draft.value.apiKey = '' })
</script>

<template>
  <p v-if="stale" role="alert" class="proxy-error">副服配置已在其他位置变更，请还原后重新编辑。</p>
  <p v-else-if="error" role="alert" class="proxy-error">{{ error }}</p>
  <p v-else-if="verified" role="status" class="proxy-inline-success">连接成功，{{ verified.serverName }}（服务 ID {{ verified.serverId }}）</p>
  <label class="proxy-field">名称（别名）
    <input v-model.trim="draft.name" required class="proxy-input" placeholder="例如 家庭影院" />
  </label>
  <label class="proxy-field">Emby 原服务器地址
    <input v-model.trim="draft.url" required class="proxy-input font-mono" type="url" placeholder="http://192.168.0.4:8096" />
  </label>
  <div class="proxy-field">
    <label :for="keyId">API Key</label>
    <div class="proxy-input-row">
      <input :id="keyId" v-model.trim="draft.apiKey" class="proxy-input" type="password" autocomplete="new-password" :required="keyRequired" :placeholder="keyRequired ? '输入副 Emby API Key' : '已保存，留空保留原密钥'" />
      <button type="button" class="proxy-refresh-button" :disabled="stale" @click="submit('test')">{{ operation === 'test' ? '测试中…' : '测试' }}</button>
    </div>
  </div>
  <div class="proxy-field-grid">
    <label class="proxy-field">监听端口
      <input v-model.number="draft.proxyPort" required class="proxy-input font-mono" type="number" min="1024" max="65535" step="1" :aria-invalid="conflict" :aria-describedby="conflict ? helpId : undefined" />
    </label>
    <div class="proxy-field">
      <span>未关联默认来源</span>
      <SelectMenu v-model="draft.defaultSource" label="未关联默认来源" density="compact" class="w-full" :options="sources" :menu-min-width="180" />
    </div>
    <p v-if="conflict" :id="helpId" class="proxy-error col-span-full" role="alert">该端口已由主 302 或其他副 Emby 使用。</p>
  </div>
  <div class="proxy-switch-list">
    <SettingSwitch v-model="draft.proxyEnabled" trailing label="启用独立 302" />
    <SettingSwitch v-model="draft.allowDownload" trailing label="允许下载原文件" title="仍需此副 Emby 的用户下载权限。" />
  </div>
  <details ref="advanced" class="proxy-details">
    <summary class="proxy-summary">高级设置与整理刷新<IconChevronDown class="proxy-chevron" :size="17" aria-hidden="true" /></summary>
    <div class="proxy-details-body">
      <label class="proxy-field proxy-field-label">直链缓存时间（分钟）
        <input v-model.number="draft.directLinkCacheMinutes" required class="proxy-input" type="number" min="0" max="30" step="1" />
      </label>
      <p class="proxy-help">默认 9 分钟，0 为关闭，最长 30 分钟。</p>
      <SettingSwitch v-model="draft.refreshAfterOrganize" trailing label="媒体整理完成后通知刷新此副 Emby" />
      <div class="proxy-field">
        <label class="proxy-field proxy-field-label">路径替换
          <textarea ref="mappings" v-model="draft.refreshPathMappings" class="proxy-input resize-y" rows="3" placeholder="/media/movies => /movies"
            :aria-invalid="mappingError" @input="mappingError && (error = '')" />
        </label>
        <p v-if="retainedMappings" class="proxy-pending">整理刷新已关闭。保存时仍会校验这些路径，不再使用时可清空。</p>
        <p class="proxy-help">每行一条“Cinema115 中的路径 =&gt; Emby 中的路径”。左边填整理目标目录，右边填 Emby 中同一目录的路径。两端一致可留空。</p>
      </div>
    </div>
  </details>
</template>
