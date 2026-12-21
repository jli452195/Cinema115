<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import SegmentedControl from './SegmentedControl.vue'
import SettingSwitch from './SettingSwitch.vue'
import SelectMenu from './SelectMenu.vue'
import { tgtoDriveRequest } from '../lib/tgtodrive-api'
import type { TgtoDriveConfigView } from '../types/tgtoDrive'
import { useToast } from '../composables/useToast'

const props = defineProps<{ token: string }>()
const toast = useToast()
const lifecycle = new AbortController()
const config = ref<TgtoDriveConfigView>()
const mode = ref<TgtoDriveConfigView['authMode']>('password')
const baseUrl = ref(''), username = ref(''), secret = ref('')
const autoLogin = ref(true), confirmClear = ref(false)
const kind = ref<'movie' | 'tv'>('tv'), searchID = ref('106449')
const searchResult = ref(''), error = ref('')
type Action = 'load' | 'save' | 'verify' | 'clear' | 'test'
const busy = ref<Action | ''>('')
const sameAddress = computed(() => baseUrl.value.trim().replace(/\/+$/, '') === config.value?.baseUrl.replace(/\/+$/, ''))
const canReuse = computed(() => config.value?.configured && sameAddress.value && config.value.authMode === mode.value
  && (mode.value === 'token' ? config.value.hasToken : config.value.username === username.value.trim()))
const dirty = computed(() => !canReuse.value || !!secret.value || (mode.value === 'password' && autoLogin.value !== config.value?.autoLogin))
watch(mode, () => { secret.value = ''; searchResult.value = ''; error.value = '' })

async function run(action: Action) {
  if (busy.value) return
  busy.value = action
  error.value = ''; searchResult.value = ''; confirmClear.value = false
  const signal = lifecycle.signal
  try {
    if (action === 'test') {
      const tmdbId = Number(searchID.value)
      if (!Number.isSafeInteger(tmdbId) || tmdbId < 1) throw new Error('请输入有效的 TMDB 编号')
      const result = await tgtoDriveRequest<{ count: number }>(props.token, signal, 'search-test', 'POST', { kind: kind.value, tmdbId })
      searchResult.value = `${kind.value === 'tv' ? '剧集' : '电影'} ${tmdbId}，命中 ${result.count} 条资源。`
      return
    }
    const method = action === 'load' ? 'GET' : action === 'clear' ? 'DELETE' : 'POST'
    const body = action === 'save' ? {
      baseUrl: baseUrl.value.trim(), authMode: mode.value,
      ...(mode.value === 'token'
        ? { token: secret.value.trim() || undefined }
        : { username: username.value.trim(), password: secret.value || undefined, autoLogin: autoLogin.value }),
    } : undefined
    const next = await tgtoDriveRequest<TgtoDriveConfigView>(props.token, signal, action === 'verify' ? 'verify' : 'config', method, body)
    config.value = next
    mode.value = next.authMode || 'password'
    baseUrl.value = next.baseUrl || ''; username.value = next.username || ''
    autoLogin.value = next.configured ? next.autoLogin : true
    if (action === 'save') toast.success('TgtoDrive 配置已保存。')
    if (action === 'clear') toast.success('已清空 TgtoDrive 配置。')
  } catch (reason) {
    if (!signal.aborted) error.value = reason instanceof Error ? reason.message : 'TgtoDrive 请求失败'
  } finally {
    secret.value = ''
    busy.value = ''
  }
}

onMounted(() => run('load'))
onBeforeUnmount(() => { lifecycle.abort(); secret.value = '' })
</script>

<template>
  <section aria-labelledby="tgtodrive-title" class="settings-card [overflow-wrap:anywhere]">
    <div class="settings-heading">
      <h2 id="tgtodrive-title" class="settings-title">TgtoDrive（RE0）</h2>
      <span class="settings-status" :class="config?.configured ? 'settings-status-success' : 'settings-status-neutral'">
        {{ config ? (config.configured ? '已配置' : '未配置') : (error ? '读取失败' : '读取中…') }}
      </span>
    </div>
    <p class="settings-desc">获取 115 分享链接，通过 Cinema115 转存或生成 STRM。</p>
    <form @submit.prevent="run('save')">
      <fieldset class="settings-fields" :disabled="!!busy || !config">
        <SegmentedControl v-model="mode" label="TgtoDrive 鉴权方式" class="settings-field-full max-w-full" density="compact"
          :options="[{ value: 'password', label: '账号密码登录' }, { value: 'token', label: 'OpenAPI 令牌' }]" />
        <label class="settings-label settings-field-full">TgtoDrive 地址
          <input v-model="baseUrl" type="url" required placeholder="http://192.168.0.3:12366" autocomplete="url" spellcheck="false" class="settings-input" />
        </label>
        <template v-if="mode === 'password'">
          <label class="settings-label">管理账号<input v-model="username" required autocomplete="username" class="settings-input" /></label>
          <label class="settings-label">管理密码
            <input v-model="secret" type="password" :required="!canReuse" :placeholder="canReuse ? '留空保留原密码' : ''" autocomplete="current-password" class="settings-input" />
          </label>
          <SettingSwitch v-model="autoLogin" class="settings-field-full" label="自动重新登录" />
        </template>
        <label v-else class="settings-label settings-field-full">Bearer Token
          <input v-model="secret" aria-label="Bearer Token" type="password" :required="!canReuse" :placeholder="canReuse ? '留空保留原令牌' : ''" autocomplete="off" class="settings-input" />
          <span class="settings-hint">在 TgtoDrive 的「实用工具」中打开 OpenAPI 创建令牌。</span>
        </label>
      </fieldset>
      <div class="settings-actions">
        <button v-if="config?.configured" type="button" class="settings-button settings-button-secondary" :disabled="!!busy || dirty" @click="run('verify')">{{ busy === 'verify' ? '检测中…' : '重新检测' }}</button>
        <button type="submit" class="settings-button settings-button-primary" :disabled="!!busy || !config">{{ busy === 'save' ? '验证中…' : '保存并验证' }}</button>
      </div>
    </form>
    <p v-if="error" role="alert" class="settings-feedback settings-feedback-error mt-3">
      {{ error }} <button v-if="!config" type="button" class="underline" @click="run('load')">重新加载</button>
    </p>
    <template v-if="config?.configured">
      <p v-if="dirty" class="settings-hint">当前显示已保存配置的状态。请先保存修改，再检测或测试搜索。</p>
      <dl class="mt-5 grid gap-3 rounded-xl bg-slate-50 p-4 text-sm text-slate-800 dark:bg-slate-950 dark:text-slate-200 sm:grid-cols-2">
        <div v-for="entry in [{ label: '会话状态', value: config.session }, { label: 'RE0 授权', value: config.re0 }]" :key="entry.label">
          <dt>{{ entry.label }}</dt>
          <dd class="mt-1" :class="entry.value.ok ? 'text-emerald-700 dark:text-emerald-400' : 'text-amber-700 dark:text-amber-400'">{{ entry.value.message || (entry.value.ok ? '正常' : '尚未验证') }}</dd>
        </div>
        <div><dt>RE0 账号</dt><dd class="mt-1">{{ [config.re0.nickname, config.re0.username].filter(Boolean).join(' · ') || '暂未获取' }}</dd></div>
        <div><dt>当前积分</dt><dd class="mt-1">{{ config.re0.points ?? '暂未获取' }} · {{ config.re0.checkedInToday == null ? '签到状态未知' : config.re0.checkedInToday ? '今日已签到' : '今日未签到' }}</dd></div>
      </dl>
      <p v-if="config.checkedAt" class="settings-hint">最近检测：{{ new Date(config.checkedAt).toLocaleString() }}</p>
      <form class="mt-4" @submit.prevent="run('test')">
        <fieldset :disabled="!!busy || dirty || !config.session.ok || !config.re0.ok" class="flex min-w-0 flex-wrap items-end gap-3">
          <label class="settings-label">影视类型<SelectMenu v-model="kind" label="影视类型" :options="[{ value: 'tv', label: '剧集' }, { value: 'movie', label: '电影' }]" /></label>
          <label class="settings-label flex-1 basis-32">TMDB 编号<input v-model="searchID" required inputmode="numeric" pattern="[1-9][0-9]*" class="settings-input" /></label>
          <button type="submit" class="settings-button settings-button-secondary">{{ busy === 'test' ? '搜索中…' : '测试搜索' }}</button>
        </fieldset>
      </form>
      <p v-if="searchResult" role="status" class="settings-feedback settings-feedback-success mt-4">{{ searchResult }}</p>
      <div class="settings-clear-row">
        <p class="settings-hint">{{ confirmClear ? '确定清空 TgtoDrive 的连接和登录信息？' : '清空仅影响此来源，NanShare 配置保持不变。' }}</p>
        <div class="settings-clear-actions">
          <button v-if="!confirmClear" type="button" class="settings-button settings-button-danger" :disabled="!!busy" @click="confirmClear = true">清空配置</button>
          <template v-else>
            <button type="button" class="settings-button settings-button-danger-solid" @click="run('clear')">确认清空</button>
            <button type="button" class="settings-button settings-button-secondary" @click="confirmClear = false">取消</button>
          </template>
        </div>
      </div>
    </template>
  </section>
</template>
