<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId } from 'vue'
import { IconChevronDown } from '@tabler/icons-vue'
import { memberRequest } from '../types/memberPlayback'
import SegmentedControl from './SegmentedControl.vue'

const props = defineProps<{ token: string; disabled: boolean }>()
const modes = [
  { label: '多设备并行', value: 'parallel' },
  { label: '单设备心跳熔断', value: 'heartbeat_takeover' },
]
const policy = ref({ mode: 'parallel', silenceSeconds: 60 })
const saved = ref({ ...policy.value })
const loaded = ref(false), reading = ref(false), saving = ref(false)
const readError = ref(''), saveError = ref(''), notice = ref('')
const lifecycle = new AbortController()
const heartbeat = computed(() => policy.value.mode === 'heartbeat_takeover')
const dirty = computed(() => loaded.value && (policy.value.mode !== saved.value.mode ||
  (heartbeat.value && policy.value.silenceSeconds !== saved.value.silenceSeconds)))
const busy = computed(() => reading.value || saving.value)
const locked = computed(() => props.disabled || busy.value || !loaded.value || !!readError.value)
const silenceId = useId(), silenceHelpId = useId()

async function refresh() {
  if (busy.value || dirty.value) return
  reading.value = true; readError.value = ''; saveError.value = ''; notice.value = ''
  try {
    const data = await memberRequest(props.token, lifecycle.signal, '/device-policy')
    policy.value = { mode: data.mode || 'parallel', silenceSeconds: data.silenceSeconds ?? 60 }
    saved.value = { ...policy.value }; loaded.value = true
  } catch (e) {
    if (!lifecycle.signal.aborted) readError.value = e instanceof Error ? e.message : '读取设备策略失败'
  } finally { reading.value = false }
}
async function save() {
  if (locked.value || !dirty.value) return
  saving.value = true; saveError.value = ''; notice.value = ''
  try {
    // 切回并行后不提交已隐藏的心跳草稿，尤其是未通过校验的输入。
    const body = { mode: policy.value.mode, silenceSeconds: heartbeat.value ? policy.value.silenceSeconds : saved.value.silenceSeconds }
    policy.value = await memberRequest(props.token, lifecycle.signal, '/device-policy', body)
    saved.value = { ...policy.value }; notice.value = '设备策略已保存，对后续取链请求生效。'
  } catch (e) {
    if (!lifecycle.signal.aborted) saveError.value = e instanceof Error ? e.message : '保存设备策略失败'
  } finally { saving.value = false }
}
function restore() {
  policy.value = { ...saved.value }
  saveError.value = ''; notice.value = ''
}
defineExpose({ dirty, refresh, busy })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section class="proxy-card proxy-policy" aria-labelledby="proxy-device-title">
    <form @submit.prevent="save">
      <header class="proxy-policy-head">
        <div>
          <h2 id="proxy-device-title" class="proxy-card-title">全局播放设备策略</h2>
          <p class="proxy-help">统一作用于主 Emby 与所有副 Emby，关联账号共用同一主成员设备主体。</p>
        </div>
        <SegmentedControl v-model="policy.mode" :options="modes" label="播放设备策略" appearance="soft" :disabled="locked" />
      </header>
      <p v-if="readError" role="alert" class="proxy-alert is-error">
        {{ readError }} <button type="button" :disabled="disabled || busy" class="underline" @click="refresh">重试读取</button>
      </p>
      <template v-else-if="loaded">
        <p v-if="!heartbeat" class="proxy-help">同一用户可在多个设备同时播放，各设备独立占用共享池逻辑名额。同服和跨服关联账号共用同一池分配。</p>
        <template v-else>
          <div class="proxy-heartbeat">
            <div>
              <label :for="silenceId" class="proxy-field-label">心跳静默时间</label>
              <p :id="silenceHelpId" class="proxy-help">原设备持续上报时拒绝其他设备，静默超时后新设备成功授权才接替。默认 60 秒，可设为 30 至 180 秒。</p>
            </div>
            <div class="flex items-center gap-2">
              <input :id="silenceId" v-model.number="policy.silenceSeconds" type="number" min="30" max="180" step="1" required
                :disabled="locked" aria-label="心跳静默时间（秒）" :aria-describedby="silenceHelpId" class="proxy-input tabular-nums" />
              <span class="proxy-help">秒</span>
            </div>
          </div>
          <details class="proxy-details">
            <summary class="proxy-summary">查看接替规则<IconChevronDown :size="16" class="proxy-chevron" aria-hidden="true" /></summary>
            <p class="proxy-help">暂停仍上报时继续占位，同设备切集与预加载可复用。优先沿用原设备健康小号并借用原名额，正常停止后的名额也可继承。成功后事务转交，旧会话不再占用容量。跨 UID 时新小号仍需空位，失败保留原设备。缺少可信设备信息必须通过反代重新登录。切换策略不会主动停止已有播放，已签发直链不能撤回。逻辑名额不代表真实视频连接数。</p>
          </details>
        </template>
      </template>
      <p v-if="saveError" role="alert" class="proxy-alert is-error">{{ saveError }}</p>
      <footer class="proxy-policy-foot">
        <p role="status" :class="dirty ? 'proxy-pending' : notice ? 'proxy-inline-success' : 'proxy-help'">
          {{ dirty ? '待保存' : readError ? '读取失败' : reading ? '读取中…' : notice || '已同步' }}
        </p>
        <div class="proxy-footer-actions">
          <button v-if="dirty" type="button" :disabled="locked" class="proxy-secondary-button" @click="restore">还原修改</button>
          <button type="submit" :disabled="locked || !dirty" class="proxy-button">{{ saving ? '正在保存…' : '保存设备策略' }}</button>
        </div>
      </footer>
    </form>
  </section>
</template>
