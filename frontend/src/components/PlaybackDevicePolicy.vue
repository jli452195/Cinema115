<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId } from 'vue'
import { IconChevronDown, IconAdjustmentsHorizontal } from '@tabler/icons-vue'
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
const rulesOpen = ref(false), rulesId = useId(), silenceHelpId = useId()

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
  rulesOpen.value = false
  policy.value = { ...saved.value }
  saveError.value = ''; notice.value = ''
}
defineExpose({ dirty, refresh, busy })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section class="proxy-policy" aria-labelledby="proxy-device-title">
    <div class="proxy-strip">
      <form @submit.prevent="save">
        <h2 id="proxy-device-title"><IconAdjustmentsHorizontal :size="15" aria-hidden="true" />全局播放设备策略</h2>
        <SegmentedControl v-model="policy.mode" :options="modes" label="播放设备策略" appearance="subtle" density="compact" :disabled="locked" @change="rulesOpen = false" />
        <template v-if="loaded && !readError">
          <div v-if="heartbeat" class="proxy-silence">
            静默
            <input v-model.number="policy.silenceSeconds" type="number" min="30" max="180" step="1" required
              :disabled="locked" aria-label="心跳静默时间（秒）" :aria-describedby="silenceHelpId" class="proxy-input tabular-nums" />
            秒后允许接替
            <span :id="silenceHelpId" class="sr-only">默认 60 秒，可设为 30 至 180 秒。原设备持续上报时拒绝其他设备，静默超时后新设备成功授权才接替。</span>
            <button type="button" class="proxy-quiet-button" :aria-controls="rulesId" :aria-expanded="rulesOpen" @click="rulesOpen = !rulesOpen">
              {{ rulesOpen ? '收起规则' : '接替规则' }}<IconChevronDown :size="13" :class="{ 'rotate-180': rulesOpen }" aria-hidden="true" />
            </button>
          </div>
          <p v-else class="proxy-help">各设备独立占位，关联账号共用同一池分配</p>
          <div v-if="dirty" class="proxy-footer-actions">
            <button type="button" :disabled="locked" class="proxy-refresh-button" @click="restore">还原</button>
            <button type="submit" :disabled="locked" class="proxy-button">{{ saving ? '正在保存…' : '保存策略' }}</button>
          </div>
          <span v-else class="proxy-help ml-auto" role="status">{{ reading ? '读取中…' : '已同步' }}</span>
        </template>
        <p v-if="readError" role="alert" class="proxy-error">
          {{ readError }} <button type="button" :disabled="disabled || busy" class="underline" @click="refresh">重试读取</button>
        </p>
      </form>
      <div class="proxy-debug"><slot /></div>
    </div>
    <Transition name="proxy-rules">
      <div v-show="heartbeat && rulesOpen" :id="rulesId" class="proxy-rule-drawer">
        <div>
          <p>统一作用于主 Emby 与所有副 Emby，关联账号共用同一主成员设备主体。原设备持续上报时拒绝其他设备，静默超时后新设备成功授权才接替。默认 60 秒，可设为 30 至 180 秒。</p>
          <p>暂停仍上报时继续占位，同设备切集与预加载可复用。优先沿用原设备健康小号并借用原名额，正常停止后的名额也可继承。成功后事务转交，旧会话不再占用容量。跨 UID 时新小号仍需空位，失败保留原设备。缺少可信设备信息必须通过反代重新登录。切换策略不会主动停止已有播放，已签发直链不能撤回。逻辑名额不代表真实视频连接数。</p>
        </div>
      </div>
    </Transition>
    <p v-if="saveError" role="alert" class="proxy-alert is-error">{{ saveError }}</p>
    <p v-else-if="notice && !dirty" role="status" class="proxy-alert proxy-inline-success">{{ notice }}</p>
  </section>
</template>
