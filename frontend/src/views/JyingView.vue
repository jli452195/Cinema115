<script setup lang="ts">
import '../styles/resourceSettings.css'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import SelectMenu from '../components/SelectMenu.vue'
import { useToast } from '../composables/useToast'
import {
  jyingRequest,
  type JyingCheckinResult,
  type JyingCheckinStats,
  type JyingConfigView,
  type JyingRoute,
} from '../types/jying'

const props = defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()

const lifecycle = new AbortController()
const toast = useToast()

const config = ref<JyingConfigView>()
const route = ref<JyingRoute>('cn')
const apiKey = ref('')
const busy = ref<'load' | 'save' | 'clear' | ''>('load')
const error = ref('')
const confirmClear = ref(false)

const checkin = ref<JyingCheckinStats>()
const checkinBusy = ref<'load' | 'do' | ''>('')
const checkinError = ref('')

const routeOptions: { value: JyingRoute; label: string }[] = [
  { value: 'cn', label: '国内路线（https://jying.top）' },
  { value: 'global', label: '海外主路线（https://www.jying.top）' },
]

const cooldownActive = computed(() => {
  if (!config.value?.cooldownUntil) return false
  const ts = Date.parse(config.value.cooldownUntil)
  return Number.isFinite(ts) && ts > Date.now()
})

const cooldownLabel = computed(() => {
  if (!config.value?.cooldownUntil) return ''
  const date = new Date(config.value.cooldownUntil)
  if (Number.isNaN(date.getTime())) return config.value.cooldownUntil
  return date.toLocaleString('zh-CN', { hour12: false })
})

function applyConfig(view: JyingConfigView) {
  config.value = view
  route.value = view.route === 'global' ? 'global' : 'cn'
}

async function loadConfig() {
  busy.value = 'load'
  error.value = ''
  try {
    const view = await jyingRequest<JyingConfigView>(props.token, 'config', lifecycle.signal)
    if (lifecycle.signal.aborted) return
    applyConfig(view)
    if (view.configured) {
      void loadCheckin()
    } else {
      checkin.value = undefined
      checkinError.value = ''
    }
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      error.value = reason instanceof Error ? reason.message : '读取聚影配置失败'
    }
  } finally {
    busy.value = ''
  }
}

async function saveConfig() {
  if (busy.value) return
  busy.value = 'save'
  error.value = ''
  try {
    const view = await jyingRequest<JyingConfigView>(
      props.token,
      'config',
      lifecycle.signal,
      'POST',
      { route: route.value, apiKey: apiKey.value.trim() },
    )
    if (lifecycle.signal.aborted) return
    applyConfig(view)
    apiKey.value = ''
    toast.success('聚影个人 API Key 验证通过，详情页搜索入口已开启。')
    void loadCheckin()
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      error.value = reason instanceof Error ? reason.message : '保存聚影配置失败'
    }
  } finally {
    busy.value = ''
  }
}

async function clearConfig() {
  if (busy.value) return
  busy.value = 'clear'
  error.value = ''
  try {
    const view = await jyingRequest<JyingConfigView>(props.token, 'config', lifecycle.signal, 'DELETE')
    if (lifecycle.signal.aborted) return
    applyConfig(view)
    apiKey.value = ''
    confirmClear.value = false
    checkin.value = undefined
    checkinError.value = ''
    toast.success('本项目保存的聚影个人 API Key 已清除。')
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      error.value = reason instanceof Error ? reason.message : '清除聚影配置失败'
    }
  } finally {
    busy.value = ''
  }
}

async function loadCheckin() {
  if (checkinBusy.value || !config.value?.configured) return
  checkinBusy.value = 'load'
  checkinError.value = ''
  try {
    const stats = await jyingRequest<JyingCheckinStats>(props.token, 'checkin', lifecycle.signal)
    if (!lifecycle.signal.aborted) checkin.value = stats
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      checkinError.value = reason instanceof Error ? reason.message : '读取签到状态失败'
    }
  } finally {
    checkinBusy.value = ''
  }
}

async function doCheckin() {
  if (checkinBusy.value || !config.value?.configured) return
  checkinBusy.value = 'do'
  checkinError.value = ''
  try {
    const result = await jyingRequest<JyingCheckinResult>(props.token, 'checkin', lifecycle.signal, 'POST', {})
    if (lifecycle.signal.aborted) return
    checkin.value = {
      checkedToday: result.checkedToday,
      myTotalDays: result.myTotalDays,
      rewardPoints: checkin.value?.rewardPoints ?? result.pointsAwarded,
      today: result.today,
      nextResetAt: result.nextResetAt,
      todayCheckinCount: result.todayCheckinCount,
      totalCheckinUsers: result.totalCheckinUsers,
    }
    toast.success(result.message || (result.alreadyChecked ? '今日已签到' : '签到成功'))
  } catch (reason) {
    if (!lifecycle.signal.aborted) {
      checkinError.value = reason instanceof Error ? reason.message : '每日签到失败'
    }
  } finally {
    checkinBusy.value = ''
  }
}

onMounted(loadConfig)
onBeforeUnmount(() => {
  lifecycle.abort()
  apiKey.value = ''
})
</script>

<template>
  <ManagementLayout
    title="聚影配置"
    description="使用免 AppID 个人 API Key 接入聚影，按 TMDB 精确匹配详情页网盘与磁力资源。"
    content-class="resource-settings"
    :parent="{ label: '资源配置', to: '/resources' }"
    @logout="$emit('logout')"
  >
    <div class="settings-stack">
      <p v-if="error" role="alert" class="settings-feedback settings-feedback-error">
        {{ error }}
        <button v-if="!config" type="button" class="ml-3 underline" @click="loadConfig">重新加载</button>
      </p>

      <p v-if="cooldownActive" role="status" class="settings-feedback settings-feedback-warning">
        当前聚影接口处于限流或冷静期保护中，预计恢复时间：{{ cooldownLabel }}。恢复前不会向聚影发送新请求。
      </p>

      <form id="jying-config-form" class="settings-card" @submit.prevent="saveConfig">
        <div class="settings-heading">
          <h2 class="settings-title">路线与个人 API Key</h2>
          <div class="settings-status-group">
            <span v-if="config?.apiKeyMasked" class="settings-status settings-status-info tabular-nums">
              {{ config.apiKeyMasked }}
            </span>
            <span class="settings-status" :class="config?.configured ? 'settings-status-success' : 'settings-status-neutral'">
              {{ config ? (config.configured ? '已配置' : '未配置') : (error ? '读取失败' : '读取中…') }}
            </span>
          </div>
        </div>
        <p class="settings-desc">
          仅调用免 AppID 个人直连接口（/api/read/v1/* 与 /api/key/v1/checkin/*），不产生应用绑定；密钥使用本地加密保存，不回传前端或写入日志。
        </p>

        <fieldset :disabled="!!busy || !config" class="settings-fields">
          <label class="settings-label">
            访问路线
            <SelectMenu
              v-model="route"
              label="聚影访问路线"
              :options="routeOptions"
              :disabled="!!busy || !config"
            />
          </label>
          <label class="settings-label">
            个人 API Key
            <input
              v-model="apiKey"
              type="password"
              :required="!config?.configured"
              maxlength="256"
              autocomplete="off"
              spellcheck="false"
              :placeholder="config?.configured ? '留空保留当前个人 API Key' : '前往聚影个人中心 → 接入复制个人 API Key'"
              class="settings-input"
            />
          </label>
        </fieldset>

        <p class="settings-hint">
          保存前会校验个人 API Key 连通性；仅在管理员手动点击详情页“聚影搜索”时串行请求，严格遵守单并发限制并启用本地内存缓存。
        </p>
        <div class="settings-links mt-2">
          <a href="https://jying.top/profile?section=integration" target="_blank" rel="noopener noreferrer" class="settings-link">
            前往聚影个人中心获取 Key
          </a>
          <a href="https://jying.top/api-developer-guide#personal-access" target="_blank" rel="noopener noreferrer" class="settings-link">
            查看免 AppID 接口说明
          </a>
        </div>

        <div class="settings-actions">
          <button type="submit" :disabled="!!busy || !config" class="settings-button settings-button-primary">
            {{ busy === 'save' ? '验证并保存中…' : '保存并验证' }}
          </button>
        </div>

        <div class="settings-clear-row">
          <p class="settings-hint">清除本项目保存的个人 API Key 与搜索缓存，不会撤销或影响聚影站内密钥。</p>
          <div class="settings-clear-actions">
            <button
              v-if="!confirmClear"
              type="button"
              :disabled="!!busy || !config?.configured"
              class="settings-button settings-button-danger"
              @click="confirmClear = true"
            >
              清除聚影配置
            </button>
            <template v-else>
              <button type="button" :disabled="!!busy" class="settings-button settings-button-danger-solid" @click="clearConfig">
                {{ busy === 'clear' ? '清除中…' : '确认清除' }}
              </button>
              <button type="button" :disabled="!!busy" class="settings-button settings-button-secondary" @click="confirmClear = false">
                取消
              </button>
            </template>
          </div>
        </div>
      </form>

      <section v-if="config?.configured" class="settings-card" aria-labelledby="jying-checkin-title">
        <div class="settings-heading">
          <h2 id="jying-checkin-title" class="settings-title">每日签到</h2>
          <span
            v-if="checkin"
            class="settings-status"
            :class="checkin.checkedToday ? 'settings-status-success' : 'settings-status-neutral'"
          >
            {{ checkin.checkedToday ? '今日已签到' : '今日未签到' }}
          </span>
        </div>
        <p class="settings-desc">
          通过个人 API Key 为本人执行每日签到以积累积分与经验（账号等级越高，聚影 API 风控保护越宽松）。
        </p>

        <p v-if="checkinError" role="alert" class="settings-feedback settings-feedback-error mt-3">
          {{ checkinError }}
        </p>

        <dl v-if="checkin" class="jying-checkin-metrics">
          <div>
            <dt>累计签到</dt>
            <dd class="tabular-nums">{{ checkin.myTotalDays }} 天</dd>
          </div>
          <div>
            <dt>签到奖励</dt>
            <dd class="tabular-nums">+{{ checkin.rewardPoints }} 积分</dd>
          </div>
          <div>
            <dt>当前签到日</dt>
            <dd class="tabular-nums">{{ checkin.today }}</dd>
          </div>
          <div>
            <dt>今日全站签到</dt>
            <dd class="tabular-nums">{{ checkin.todayCheckinCount }} / {{ checkin.totalCheckinUsers }}</dd>
          </div>
        </dl>

        <div class="settings-actions">
          <button
            type="button"
            :disabled="!!checkinBusy || !!busy"
            class="settings-button settings-button-secondary"
            @click="loadCheckin"
          >
            {{ checkinBusy === 'load' ? '刷新中…' : '刷新状态' }}
          </button>
          <button
            type="button"
            :disabled="!!checkinBusy || !!busy || checkin?.checkedToday"
            class="settings-button settings-button-primary"
            @click="doCheckin"
          >
            {{ checkinBusy === 'do' ? '签到中…' : checkin?.checkedToday ? '今日已签到' : '立即签到' }}
          </button>
        </div>
      </section>
    </div>
  </ManagementLayout>
</template>

<style scoped>
.jying-checkin-metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px 16px;
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 14px;
  background: rgb(var(--color-slate-50));
  border: 1px solid rgb(var(--color-slate-200) / 0.8);
}
.dark .jying-checkin-metrics {
  background: rgb(var(--color-slate-950) / 0.65);
  border-color: rgb(var(--color-slate-800));
}
.jying-checkin-metrics dt {
  font-size: 12px;
  color: rgb(var(--color-slate-500));
}
.dark .jying-checkin-metrics dt {
  color: rgb(var(--color-slate-400));
}
.jying-checkin-metrics dd {
  margin: 4px 0 0;
  font-size: 15px;
  font-weight: 600;
  color: rgb(var(--color-slate-900));
}
.dark .jying-checkin-metrics dd {
  color: rgb(var(--color-slate-100));
}
@media (max-width: 639px) {
  .jying-checkin-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
