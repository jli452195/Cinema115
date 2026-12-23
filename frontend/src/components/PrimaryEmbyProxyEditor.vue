<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { IconChevronDown } from '@tabler/icons-vue'
import { primaryProxy, type EmbyProxyStatus } from '../types/embyProxy'
import SettingSwitch from './SettingSwitch.vue'
import ProxyConfigDialog from './ProxyConfigDialog.vue'

const props = defineProps<{ token: string; status: EmbyProxyStatus; occupied: number[] }>()
const emit = defineEmits<{ close: []; saved: [status: EmbyProxyStatus] }>()
const lifecycle = new AbortController()
const draft = ref({ ...props.status.config }), draftAllowDownload = ref(props.status.allowDownload)
const busy = ref(false), error = ref('')
const conflict = computed(() => props.occupied.includes(draft.value.port))
const downloadDirty = computed(() => draftAllowDownload.value !== props.status.allowDownload)
const dirty = computed(() => downloadDirty.value || JSON.stringify(draft.value) !== JSON.stringify(props.status.config))

function restore() {
  draft.value = { ...props.status.config }
  draftAllowDownload.value = props.status.allowDownload
  error.value = ''
}
async function save() {
  if (busy.value || conflict.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await primaryProxy(props.token, lifecycle.signal, {
      ...draft.value,
      allowDownload: downloadDirty.value ? draftAllowDownload.value : undefined,
    })
    if (!lifecycle.signal.aborted) emit('saved', result)
  } catch (e) {
    if (!lifecycle.signal.aborted) error.value = e instanceof Error ? e.message : '保存反代配置失败'
  } finally { busy.value = false }
}
defineExpose({ dirty, busy })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <ProxyConfigDialog editor-class="primary-editor" title="配置主 Emby 302" description="与主 Emby 媒体索引、追更和邀请共用同一服务器。"
    close-label="关闭主 Emby 设置" discard-message="有未保存的主 Emby 反代设置，是否放弃修改？"
    :dirty="dirty" :busy="busy" :error="error" :save-disabled="conflict" :save-label="busy ? '正在保存…' : '保存主反代配置'"
    @close="emit('close')" @save="save">
    <div class="proxy-switch-list">
      <SettingSwitch
        v-model="draft.enabled"
        trailing
        label="启用 302 并接管播放"
        description="保存后生效。播放遵循 Emby 权限和网盘条件，始终禁止转码与重新封装。"
      >
        <p v-if="draft.enabled !== status.config.enabled" class="proxy-pending">{{ draft.enabled ? '待保存后启动入口' : '待保存后停止入口' }}</p>
      </SettingSwitch>
      <SettingSwitch
        v-model="draftAllowDownload"
        trailing
        label="允许下载原文件"
        description="反代运行时开放下载，仍需 Emby 下载权限和网盘绑定。"
      />
    </div>
    <div class="proxy-field-grid">
      <div class="proxy-field">
        <label for="proxy-url" class="proxy-field-label">Emby 原服务器地址</label>
        <input id="proxy-url" v-model.trim="draft.url" type="url" :required="draft.enabled" placeholder="http://192.168.0.3:8096" class="proxy-input" aria-describedby="proxy-url-help" />
        <p id="proxy-url-help" class="proxy-help">填写真实 Emby 地址，避开反代入口。Docker 中 localhost 指向 Cinema115 容器。</p>
      </div>
      <div class="proxy-field">
        <label for="proxy-port" class="proxy-field-label">反代监听端口</label>
        <input id="proxy-port" v-model.number="draft.port" type="number" min="1024" max="65535" step="1" required class="proxy-input tabular-nums" :aria-invalid="conflict" aria-describedby="proxy-port-help" />
        <p id="proxy-port-help" :role="conflict ? 'alert' : undefined" :class="conflict ? 'proxy-error' : 'proxy-help'">
          {{ conflict ? '该端口已由副 Emby 使用。' : '更改后需更新端口映射和播放器地址。' }}
        </p>
      </div>
    </div>
    <details class="proxy-details proxy-advanced">
      <summary class="proxy-summary">
        <span>高级设置 · <span class="proxy-help font-normal">直链缓存与调试日志</span></span>
        <IconChevronDown :size="17" class="proxy-chevron" aria-hidden="true" />
      </summary>
      <div class="proxy-details-body">
        <div class="proxy-field">
          <label for="proxy-cache-minutes" class="proxy-field-label">直链缓存时间（分钟）</label>
          <input id="proxy-cache-minutes" v-model.number="draft.directLinkCacheMinutes" type="number" min="0" max="30" step="1" required class="proxy-input proxy-input-compact tabular-nums" aria-describedby="proxy-cache-help" />
          <p id="proxy-cache-help" class="proxy-help">默认 9 分钟，0 为关闭。命中不续期，也不能延长 115 直链的有效期。</p>
        </div>
        <SettingSwitch v-model="draft.debug" trailing label="反代调试日志" description="新请求可展开取链、计时和请求详情。详情仅存内存，日志文件只保存摘要。Cookie、登录令牌及未知请求头值隐藏。" />
      </div>
    </details>
    <template #leading>
      <button v-if="dirty" type="button" :disabled="busy" class="proxy-quiet-button" @click="restore">还原修改</button>
    </template>
  </ProxyConfigDialog>
</template>
