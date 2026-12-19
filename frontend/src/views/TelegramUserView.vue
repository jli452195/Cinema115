<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  IconArrowRight, IconBrandTelegram, IconCheck, IconChevronDown, IconExternalLink, IconKey,
  IconLogout, IconRefresh, IconShieldLock, IconApps, IconDeviceMobile, IconCopy,
} from '@tabler/icons-vue'
import P115ActionDialog from '../components/P115ActionDialog.vue'
import TelegramAvatar from '../components/TelegramAvatar.vue'
import TelegramLoginDialog from '../components/TelegramLoginDialog.vue'
import { telegramAccountCache, updateTelegramAccount } from '../composables/useTelegramSettingsCache'
import { useToast } from '../composables/useToast'
import { telegramUserRequest, type TelegramUserStatus } from '../types/telegramUser'

const props = defineProps<{ token: string }>()
const toast = useToast()
const cached = telegramAccountCache.get(props.token)
const status = ref(cached?.data)
const apiId = ref(String(cached?.data.apiId || '')), apiHash = ref('')
const expanded = ref(false), guideOpen = ref(false), loginOpen = ref(false)
const busy = ref(cached?.fresh ? '' : 'load'), error = ref('')
const confirmDisconnect = ref(false), disconnectError = ref('')
const lifecycle = new AbortController()
const { signal } = lifecycle
const locked = computed(() => !!busy.value || loginOpen.value)
const stateText = computed(() => status.value?.authorized ? '已连接' : status.value?.hasSession ? '会话待检查' : '未登录')
const validId = computed(() => /^\d+$/.test(apiId.value.trim()) && Number.isSafeInteger(Number(apiId.value)) && Number(apiId.value) > 0)
const validHash = computed(() => status.value?.configured && !apiHash.value.trim() || /^[a-fA-F0-9]{32}$/.test(apiHash.value.trim()))
const canSave = computed(() => !locked.value && validId.value && validHash.value)
const message = (reason: unknown) => reason instanceof Error ? reason.message : '操作失败，请稍后重试'
const LOGIN_RESUME_KEY = 'cinema115:tg-login-open'
const resendAt = ref(Date.now() + (status.value?.resendAfterSec || 0) * 1000)

function setLoginResume(active: boolean) {
  try {
    if (active) sessionStorage.setItem(LOGIN_RESUME_KEY, '1')
    else sessionStorage.removeItem(LOGIN_RESUME_KEY)
  } catch {}
}
function shouldResumeLogin(value: TelegramUserStatus) {
  try {
    return value.configured && !value.authorized && value.stage !== 'idle' && sessionStorage.getItem(LOGIN_RESUME_KEY) === '1'
  } catch { return false }
}
function openLogin() {
  error.value = ''
  loginOpen.value = true
  setLoginResume(true)
}
function updateStatus(value: TelegramUserStatus) {
  status.value = value
  resendAt.value = Date.now() + (value.resendAfterSec || 0) * 1000
  if (value.authorized || value.stage === 'idle') setLoginResume(false)
}
function loggedIn(account: TelegramUserStatus) {
  updateStatus(account)
  loginOpen.value = false
  setLoginResume(false)
  const handle = account.username ? '@' + account.username : ''
  const name = account.name && handle ? account.name + '（' + handle + '）' : account.name || handle || 'Telegram 用户'
  toast.success('已登录账号：' + name, { title: 'Telegram 验证已通过' })
}
function closeLogin(interrupted: boolean) {
  loginOpen.value = false
  setLoginResume(false)
  // 关闭时请求可能已在服务端完成，重新读取实际进度。
  if (interrupted) void load()
}
async function load() {
  busy.value = 'load'
  error.value = ''
  try {
    const value = await telegramAccountCache.read(props.token)
    if (value && !signal.aborted) {
      updateStatus(value)
      apiId.value = String(value.apiId || '')
      if (shouldResumeLogin(value)) loginOpen.value = true
    }
  } catch (reason) {
    if (!signal.aborted) error.value = message(reason)
  } finally { if (!signal.aborted) busy.value = '' }
}
async function act(action: 'config' | 'check' | 'disconnect') {
  if (locked.value || !status.value) return
  busy.value = action
  error.value = disconnectError.value = ''
  const token = props.token
  const credentials = { apiId: Number(apiId.value.trim()), apiHash: apiHash.value.trim() }
  // 保存时读取服务端的资源 Bot，保留其他页面刚提交的配置。
  const body = action === 'config' ? async () => {
    const current = await telegramUserRequest<TelegramUserStatus>(token, 'config', signal)
    return { ...credentials, bot: current.bot }
  } : {}
  try {
    const value = await updateTelegramAccount(token, action, signal, body)
    if (signal.aborted) return
    updateStatus(value)
    if (action === 'config') {
      apiId.value = String(value.apiId)
      apiHash.value = ''
      expanded.value = guideOpen.value = false
      toast.success('Telegram API 凭据已保存')
    } else if (action === 'disconnect') {
      confirmDisconnect.value = false
      toast.info('已退出当前 Telegram 用户会话')
    } else if (value.authorized) {
      toast.success('Telegram 连接正常，可正常使用频道搜索与转发', { title: '连接正常' })
    } else toast.info('当前会话尚未登录，可以继续完成验证')
  } catch (reason) {
    if (signal.aborted) return
    if (action === 'disconnect') disconnectError.value = message(reason)
    else error.value = message(reason)
  } finally { if (!signal.aborted) busy.value = '' }
}
onMounted(() => {
  if (cached?.fresh && status.value && shouldResumeLogin(status.value)) loginOpen.value = true
  else if (!cached?.fresh) void load()
})
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <div class="tg-account-page">
    <p v-if="error" role="alert" class="tg-error">
      {{ error }}
      <button v-if="!status" type="button" class="tg-link" :disabled="!!busy" @click="load">重新读取</button>
    </p>
    <p v-if="!status && busy" class="tg-muted" role="status">正在读取账号状态</p>
    <section v-if="status?.configured" class="tg-card tg-identity-card" aria-label="用户登录状态" :aria-busy="busy === 'check'">
      <div class="tg-identity">
        <TelegramAvatar :token="token" peer-id="self" :avatar-id="status.avatarId" :size="48" class="tg-avatar">
          <IconBrandTelegram :size="26" aria-hidden="true" />
        </TelegramAvatar>
        <div class="min-w-0">
          <div class="tg-name">
            <h2>{{ status.name || 'Telegram 账号' }}</h2>
            <span class="tg-badge" :class="{ connected: status.authorized, pending: status.hasSession && !status.authorized }">{{ stateText }}</span>
          </div>
          <p v-if="status.username" class="tg-muted">@{{ status.username }}</p>
          <p v-else-if="!status.authorized" class="tg-muted">{{ status.hasSession ? '已有保存的会话，可尝试恢复连接。' : '登录后即可使用频道搜索与转发。' }}</p>
        </div>
      </div>
      <div class="tg-actions">
        <button v-if="status.hasSession || status.authorized" type="button" class="tg-button" :class="{ primary: !status.authorized }" :disabled="locked" @click="act('check')">
          <IconRefresh :size="16" aria-hidden="true" :class="{ 'motion-safe:animate-spin': busy === 'check' }" />
          {{ busy === 'check' ? '检查中' : status.authorized ? '检查连接' : '恢复会话' }}
        </button>
        <button v-if="!status.authorized" type="button" class="tg-button" :class="{ primary: !status.hasSession }" :disabled="locked" @click="openLogin">
          {{ status.stage !== 'idle' ? '继续登录' : '登录账号' }}<IconArrowRight :size="16" aria-hidden="true" />
        </button>
        <button v-else type="button" class="tg-button quiet" :disabled="locked" @click="confirmDisconnect = true; disconnectError = ''"><IconLogout :size="16" aria-hidden="true" />退出账号</button>
      </div>
    </section>
    <form v-if="status" class="tg-card tg-api-card" :class="{ compact: status.configured && !expanded }" :aria-busy="busy === 'config'" @submit.prevent="canSave && act('config')">
      <div v-if="status.configured" class="tg-summary">
        <h2><IconKey :size="18" aria-hidden="true" />API 凭据</h2>
        <span class="tg-muted">API ID: {{ status.apiId }}</span>
        <span class="tg-badge connected"><IconCheck :size="13" aria-hidden="true" />已配置</span>
        <button type="button" class="tg-link" :disabled="locked" :aria-expanded="expanded" @click="expanded = !expanded">
          {{ expanded ? '收起' : '修改' }}<IconChevronDown :size="15" :class="{ 'rotate-180': expanded }" aria-hidden="true" />
        </button>
      </div>
      <template v-else>
        <h2>配置 API 凭据</h2>
        <p class="tg-muted">使用 Telegram 为你的应用分配的 API ID 和 API Hash，保存后即可登录账号。</p>
      </template>
      <template v-if="!status.configured || expanded">
        <div class="tg-guide">
          <button type="button" class="tg-link" :aria-expanded="guideOpen" @click="guideOpen = !guideOpen">
            如何获取 API 凭据？<IconChevronDown :size="15" :class="{ 'rotate-180': guideOpen }" aria-hidden="true" />
          </button>
          <ol v-if="guideOpen" aria-label="申请 API 凭据的三个步骤">
            <li><IconDeviceMobile :size="18" aria-hidden="true" /><span>1. 打开 <a href="https://my.telegram.org/apps" target="_blank" rel="noopener noreferrer">my.telegram.org/apps <IconExternalLink :size="13" aria-hidden="true" /></a>，用手机号和 Telegram 应用内的验证码登录。</span></li>
            <li><IconApps :size="18" aria-hidden="true" /><span>2. 进入 API development tools，填写应用名称和简称，选择平台后点击 Create application。已有应用可跳过创建。</span></li>
            <li><IconCopy :size="18" aria-hidden="true" /><span>3. 在 App configuration 中复制 App api_id 和 App api_hash，分别填入下方。</span></li>
          </ol>
        </div>
        <fieldset :disabled="locked" class="tg-api-fields">
          <legend class="sr-only">Telegram API 凭据</legend>
          <label>API ID<input v-model="apiId" type="text" required inputmode="numeric" autocomplete="off" placeholder="填写 API ID" /></label>
          <label>API Hash<input v-model="apiHash" type="password" autocomplete="new-password" spellcheck="false" :required="!status.configured" :placeholder="status.configured ? '已保存，留空保留' : '填写 API Hash'" /></label>
        </fieldset>
        <p v-if="apiId && !validId" class="tg-invalid" role="alert">API ID 应为正整数</p>
        <p v-else-if="apiHash && !validHash" class="tg-invalid" role="alert">API Hash 应为 32 位十六进制字符</p>
        <div class="tg-api-footer">
          <div class="tg-muted">
            <p>凭据与登录会话加密保存。<template v-if="status.hasSession">更换 API 凭据前，请先退出当前账号。</template></p>
            <button v-if="status.hasSession && !status.authorized" type="button" class="tg-link" :disabled="locked" @click="confirmDisconnect = true; disconnectError = ''">退出账号</button>
          </div>
          <button type="submit" class="tg-button primary" :disabled="!canSave">{{ busy === 'config' ? '保存中' : '保存 API' }}</button>
        </div>
      </template>
    </form>
    <p v-if="status" class="tg-help"><IconShieldLock :size="16" aria-hidden="true" /><span>验证码与二步验证密码仅用于本次登录，不会保存。资源 Bot 与频道在 <RouterLink to="/resources/telegram">搜索配置</RouterLink> 中管理。</span></p>
  </div>
  <TelegramLoginDialog v-if="loginOpen && status" :token="token" :status="status" :resend-at="resendAt" @progress="updateStatus" @authorized="loggedIn" @close="closeLogin" />
  <P115ActionDialog v-if="confirmDisconnect" title="退出 Telegram 用户账号？" :busy="busy === 'disconnect'" @close="confirmDisconnect = false">
    <p>将结束本项目保存的用户登录会话。频道搜索与转发需要重新登录后使用，API 凭据和资源 Bot 配置会保留。</p>
    <p v-if="disconnectError" role="alert" class="tg-error">{{ disconnectError }}</p>
    <template #footer>
      <button type="button" class="tg-button" :disabled="!!busy" @click="confirmDisconnect = false">保留登录</button>
      <button type="button" class="tg-button danger" :disabled="!!busy" @click="act('disconnect')">{{ busy === 'disconnect' ? '退出中' : '确认退出' }}</button>
    </template>
  </P115ActionDialog>
</template>

<style scoped>
.tg-account-page { display: grid; gap: 14px; max-width: 920px; color: rgb(var(--content-primary)); font-size: 13px; overflow-wrap: anywhere; }
.tg-card { min-width: 0; padding: 24px; border: 1px solid rgb(var(--line-default) / .8); border-radius: 20px; background: rgb(var(--surface-card)); box-shadow: 0 4px 18px rgb(15 23 42 / .035); }
.tg-card h2 { display: flex; align-items: center; gap: 8px; font-size: 17px; font-weight: 600; }
.tg-muted, .tg-help { @apply text-slate-500 dark:text-slate-400; font-size: 12px; line-height: 1.7; }
h2 + .tg-muted, .tg-name + .tg-muted { margin-top: 5px; }
.tg-identity-card, .tg-identity, .tg-actions, .tg-name, .tg-summary, .tg-api-footer { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.tg-identity-card, .tg-api-footer { justify-content: space-between; gap: 16px; }
.tg-identity { flex: 1 1 255px; flex-wrap: nowrap; gap: 14px; min-width: 0; }
.tg-avatar { @apply bg-blue-50 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300; flex: none; }
.tg-badge { @apply bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300; display: inline-flex; gap: 4px; align-items: center; padding: 3px 8px; border-radius: 999px; font-size: 11px; }
.connected { @apply bg-green-50 text-green-700 dark:bg-green-500/10 dark:text-green-300; }
.pending { @apply bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300; }
.tg-button, .tg-link, .tg-guide a { display: inline-flex; align-items: center; justify-content: center; gap: 6px; min-height: 34px; font-size: 13px; font-weight: 500; white-space: nowrap; }
.tg-button { @apply bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-200; padding: 9px 16px; border-radius: 11px; transition: background-color .15s; }
.tg-button.quiet { background: transparent; color: rgb(var(--content-secondary)); }
.tg-button:hover:not(:disabled) { @apply bg-slate-200 dark:bg-slate-700; }
.tg-button.primary { background: #2563eb; color: white; }
.tg-button.primary:hover:not(:disabled) { background: #1d4ed8; }
.tg-button.danger { background: #dc2626; color: white; }
.tg-button.danger:hover:not(:disabled) { background: #b91c1c; }
button:disabled, fieldset:disabled { opacity: .48; cursor: default; }
button:focus-visible, a:focus-visible { outline: 2px solid #2563eb; outline-offset: 3px; }
.tg-link, .tg-account-page a { @apply text-blue-600 dark:text-blue-300; }
.tg-link:hover, a:hover { text-decoration: underline; }
.tg-api-card.compact { padding-block: 14px; }
.tg-summary h2 { font-size: 14px; }
.tg-summary .tg-muted { margin-top: 0; }
.tg-summary button { margin-left: auto; }
.tg-guide { margin: 10px 0 14px; }
.tg-guide ol { display: grid; gap: 10px; margin-top: 6px; padding: 14px; background: rgb(var(--surface-hover) / .6); border-radius: 12px; line-height: 1.7; }
.tg-guide li, .tg-help { display: flex; align-items: flex-start; gap: 8px; }
.tg-guide svg, .tg-help svg { flex: none; margin-top: 2px; }
.tg-guide a { min-height: auto; }
.tg-api-fields { display: grid; grid-template-columns: minmax(90px, .75fr) minmax(0, 1.65fr); gap: 12px; }
.tg-api-fields label { display: grid; min-width: 0; gap: 7px; font-weight: 500; }
.tg-api-fields input { @apply border-slate-200 bg-slate-50 dark:border-slate-700 dark:bg-slate-950/60; width: 100%; min-width: 0; min-height: 42px; padding: 9px 11px; border-width: 1px; border-radius: 10px; outline: none; font-size: 14px; font-weight: 400; }
.tg-api-fields input:focus { border-color: #2563eb; box-shadow: 0 0 0 3px rgb(37 99 235 / .12); }
.tg-api-footer { flex-wrap: nowrap; margin-top: 18px; }
.tg-help { padding: 0 4px; }
.tg-error, .tg-invalid { @apply text-red-700 dark:text-red-300; font-size: 12px; }
.tg-invalid { margin-top: 6px; }
.tg-error { @apply bg-red-50 dark:bg-red-500/10; padding: 10px 14px; border-radius: 12px; }
.tg-error button { margin-left: 12px; }
@media (max-width: 639px) {
  .tg-card { padding: 17px; border-radius: 16px; }
  .tg-actions { width: 100%; }
  .tg-actions button { flex: 1; }
  .tg-button, .tg-link { min-height: 44px; }
  .tg-summary { gap: 6px; }
  .tg-summary h2 svg { display: none; }
  .tg-summary .tg-link { gap: 2px; }
  .tg-api-card.compact { padding-block: 8px; }
  .tg-api-fields input { font-size: 16px; }
  .tg-api-fields input::placeholder { font-size: 12px; }
}
</style>
