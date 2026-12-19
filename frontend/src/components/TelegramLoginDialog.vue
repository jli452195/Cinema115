<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { IconArrowLeft, IconBrandTelegram, IconEye, IconEyeOff, IconLoader2, IconLock, IconMessageCircle, IconRefresh, IconShieldLock } from '@tabler/icons-vue'
import QRCode from 'qrcode'
import FloatingDialog from './FloatingDialog.vue'
import OtpCodeInput from './OtpCodeInput.vue'
import SegmentedControl from './SegmentedControl.vue'
import type { DismissDecision, DismissReason } from '../composables/useMobileSheet'
import { telegramAccountCache, telegramRelayCache, updateTelegramAccount } from '../composables/useTelegramSettingsCache'
import { useToast } from '../composables/useToast'
import { telegramUserRequest, type TelegramQRLoginStatus, type TelegramUserStatus } from '../types/telegramUser'

const props = defineProps<{ token: string; status: TelegramUserStatus; resendAt: number }>()
const emit = defineEmits<{ close: [interrupted: boolean]; progress: [account: TelegramUserStatus]; authorized: [account: TelegramUserStatus] }>()
const toast = useToast()
const methods = [{ label: '扫码登录', value: 'qr' }, { label: '手机号登录', value: 'phone' }] as const
const countries: Record<string, string> = {
  '86': '中国', '852': '香港', '853': '澳门', '886': '台湾',
  '1': '美加', '44': '英国', '65': '新加坡', '81': '日本',
  '82': '韩国', '61': '澳大利亚', '49': '德国', '33': '法国',
  '7': '俄罗斯', '60': '马来西亚', '66': '泰国', '31': '荷兰',
}
const countryCodes = Object.keys(countries).sort((a, b) => b.length - a.length)
const quickDialCodes = ['86', '852', '886', '1', '44', '65', '81'] as const
const deliveryNames = { app: 'Telegram 应用内消息', sms: '手机短信', call: '语音电话', email: '邮箱验证码', other: '登录验证码' }
type Stage = 'qr' | 'phone' | 'code' | 'password'
const isCompactViewport = () => window.matchMedia('(max-width: 639px)').matches
const stage = ref<Stage>(props.status.stage !== 'idle' ? props.status.stage : isCompactViewport() ? 'phone' : 'qr')
function beforeDismiss(reason: DismissReason): DismissDecision {
  // 登录过程中屏蔽遮罩误触、下拉关闭和移动端侧滑返回，避免切后台查看验证码时意外关闭。
  if (reason === 'backdrop' || reason === 'swipe') return 'blocked'
  if (reason === 'escape' && isCompactViewport()) return 'blocked'
  return 'dismiss'
}
const busy = ref(''), error = ref('')
const dialCode = ref('86'), phone = ref(''), touched = ref(false)
const code = ref(''), shakeKey = ref(0), badCode = ref(false)
const password = ref(''), reveal = ref(false)
const phoneGroup = ref<HTMLElement>(), phoneInput = ref<HTMLInputElement>()
const otp = ref<InstanceType<typeof OtpCodeInput>>(), passwordInput = ref<HTMLInputElement>()
const now = ref(Date.now())
const timer = window.setInterval(() => { now.value = Date.now() }, 1000)
const secondsUntil = (time: number) => Math.max(0, Math.ceil((time - now.value) / 1000))
const resendSeconds = computed(() => secondsUntil(props.resendAt))
const codeLength = computed(() => Math.min(8, Math.max(4, props.status.codeLength || 5)))
const lifecycle = new AbortController()

// 采用 Q 级纠错（25% 容错，33×33 模块）绘制圆角矢量二维码与中心实心蓝标，兼顾简洁度与识别率。
function renderQrDataUrl(text: string): string {
  const { size, data } = QRCode.create(text, { errorCorrectionLevel: 'Q' }).modules
  const mid = (size - 1) / 2
  const clearRadius = Math.min(4.25, size * 0.13)
  const isFinder = (r: number, c: number) =>
    (r < 7 && c < 7) || (r < 7 && c >= size - 7) || (r >= size - 7 && c < 7)
  let dots = ''
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      if (isFinder(r, c) || Math.hypot(r - mid, c - mid) < clearRadius) continue
      if (data[r * size + c]) {
        dots += `<rect x="${(c + 0.09).toFixed(2)}" y="${(r + 0.09).toFixed(2)}" width="0.82" height="0.82" rx="0.34" fill="#0f172a"/>`
      }
    }
  }
  const finder = (x: number, y: number) =>
    `<rect x="${x + 0.5}" y="${y + 0.5}" width="6" height="6" rx="1.8" fill="none" stroke="#0f172a" stroke-width="1"/>` +
    `<rect x="${x + 2}" y="${y + 2}" width="3" height="3" rx="0.95" fill="#0f172a"/>`
  const badgeRadius = Math.min(3.65, clearRadius - 0.6)
  const iconScale = (badgeRadius / 3.65) * 0.225
  const iconX = (mid + 0.5 - 12 * iconScale - 0.15).toFixed(2)
  const iconY = (mid + 0.5 - 12 * iconScale).toFixed(2)
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" width="160" height="160" viewBox="-1 -1 ${size + 2} ${size + 2}">` +
    `<defs><linearGradient id="tg" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#38bdf8"/><stop offset="100%" stop-color="#2563eb"/></linearGradient></defs>` +
    `<rect x="-1" y="-1" width="${size + 2}" height="${size + 2}" fill="#ffffff"/>` +
    finder(0, 0) + finder(size - 7, 0) + finder(0, size - 7) + dots +
    `<circle cx="${(mid + 0.5).toFixed(2)}" cy="${(mid + 0.5).toFixed(2)}" r="${badgeRadius.toFixed(2)}" fill="url(#tg)"/>` +
    `<path transform="translate(${iconX},${iconY}) scale(${iconScale.toFixed(4)})" fill="#ffffff" d="M21.9 3.6c.4-.2.9.2.8.7l-3.1 15.1c-.2.9-1.1 1.2-1.8.7l-4.5-3.3-2.2 2.1c-.4.4-1.1.1-1.1-.5v-3.2l8.5-7.7c.2-.2 0-.5-.3-.3L7.7 13.7 3.3 12.3c-.8-.3-.8-1.4 0-1.7L21.9 3.6z"/>` +
    `</svg>`
  return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
}

const fullPhone = computed(() => '+' + dialCode.value + phone.value)
const regionName = computed(() => countries[dialCode.value] || (dialCode.value ? '国际区号' : '区号'))
const phoneError = computed(() => {
  if (!dialCode.value) return '请输入国家或地区区号'
  if (!/^[1-9]\d{0,3}$/.test(dialCode.value)) return '区号须为 1 至 4 位数字，且不能以 0 开头'
  if (!phone.value) return '请输入手机号'
  if (!/^\d+$/.test(phone.value)) return '手机号仅支持数字与区号'
  if (dialCode.value === '86' && !/^1[3-9]\d{9}$/.test(phone.value)) return '中国大陆手机号应为 11 位，且以 13 至 19 开头'
  if (!/^\+[1-9]\d{6,14}$/.test(fullPhone.value)) return '含区号共需 7 至 15 位数字'
  return ''
})
function splitInternational(raw: string) {
  const digits = raw.slice(1).replace(/\D/g, '')
  const matched = countryCodes.find(code => digits.startsWith(code))
  if (matched) {
    dialCode.value = matched
    phone.value = digits.slice(matched.length)
  } else {
    dialCode.value = digits.slice(0, 3)
    phone.value = digits.slice(3)
  }
}
function editDial(event: Event) {
  const input = event.target as HTMLInputElement
  const raw = input.value.replace(/[\s()（）-]/g, '')
  if (raw.startsWith('+') && raw.length > 5) {
    splitInternational(raw)
  } else {
    dialCode.value = raw.replace(/\D/g, '').slice(0, 4)
  }
  if (input.value !== dialCode.value) input.value = dialCode.value
  error.value = ''
}
function editPhone(event: Event) {
  const input = event.target as HTMLInputElement
  const value = input.value.replace(/[\s()（）-]/g, '')
  if (value.startsWith('+')) {
    splitInternational(value)
    if (input.value !== phone.value) input.value = phone.value
  } else {
    if (input.value !== value) input.value = value
    phone.value = value
  }
  error.value = ''
}
function pickDial(code: string) {
  dialCode.value = code
  error.value = ''
  if (!phone.value) touched.value = false
  phoneInput.value?.focus({ preventScroll: true })
}
function leavePhoneGroup(event: FocusEvent) {
  const next = event.relatedTarget as Node | null
  if (next && phoneGroup.value?.contains(next)) return
  if (phone.value || !dialCode.value || !/^[1-9]\d{0,3}$/.test(dialCode.value)) touched.value = true
}

function focusInput() {
  void nextTick(() => {
    if (stage.value === 'code') otp.value?.focus()
    else (stage.value === 'phone' ? phoneInput : passwordInput).value?.focus({ preventScroll: true })
  })
}
function show(next: Stage) {
  if (next === stage.value) return
  code.value = password.value = error.value = ''
  badCode.value = touched.value = reveal.value = false
  stage.value = next
  focusInput()
}

const qrImage = ref(''), qrExpires = ref(0), retry = ref(0)
const qrSeconds = computed(() => secondsUntil(qrExpires.value))
watch([() => stage.value === 'qr', retry], ([active], _, onCleanup) => {
  if (!active) return
  const token = props.token
  const controller = new AbortController()
  const { signal } = controller
  let poll: number, qrId = '', url = ''
  qrImage.value = error.value = ''
  qrExpires.value = 0

  function cancel(id: string) {
    void telegramUserRequest(token, 'qr-cancel', AbortSignal.timeout(10000), { qrId: id }).catch(() => {})
  }
  onCleanup(() => {
    window.clearTimeout(poll)
    controller.abort()
    if (qrId) cancel(qrId)
  })

  async function refresh() {
    try {
      // 首次响应才有编号。若用户在生成期间离开，收到编号后仅取消这一轮。
      const result = qrId
        ? await telegramUserRequest<TelegramQRLoginStatus>(token, 'qr-status?qrId=' + encodeURIComponent(qrId), signal)
        : await telegramUserRequest<TelegramQRLoginStatus>(token, 'qr-start', AbortSignal.timeout(45000), {})
      if (signal.aborted) {
        if (!qrId && result.status === 'pending') cancel(result.qrId)
        return
      }
      if (result.status !== 'pending') {
        qrId = ''
        if (result.status === 'failed' || result.status === 'cancelled') {
          error.value = result.error || (result.status === 'failed' ? '扫码登录失败' : '扫码登录已取消')
          return
        }
        // 仅在登录状态改变时更新账号缓存，并使转发配置重新读取。
        const account = await telegramAccountCache.mutate(token, () => telegramRelayCache.mutate(token, async () => result.account), value => value)
        if (signal.aborted) return
        if (result.status === 'authorized') emit('authorized', account)
        else {
          emit('progress', account)
          show('password')
        }
        return
      }
      qrId = result.qrId
      qrExpires.value = result.expiresAt || 0
      if (result.url && url !== result.url) {
        url = result.url
        qrImage.value = renderQrDataUrl(url)
      }
      poll = window.setTimeout(refresh, 1500)
    } catch (reason) {
      if (!signal.aborted) error.value = reason instanceof Error ? reason.message : '无法获取登录二维码'
    }
  }
  void refresh()
}, { immediate: true })

async function submit(action: 'send-code' | 'resend-code' | 'sign-in') {
  if (busy.value) return
  if (action === 'send-code') {
    touched.value = true
    if (phoneError.value) return
  }
  const body = action === 'send-code' ? { phone: fullPhone.value }
    : action === 'sign-in' ? { code: code.value, password: password.value } : {}
  busy.value = action
  error.value = ''
  badCode.value = false
  const { signal } = lifecycle
  try {
    const account = await updateTelegramAccount(props.token, action, signal, body)
    if (signal.aborted) return
    if (account.authorized) {
      emit('authorized', account)
      return
    }
    emit('progress', account)
    code.value = password.value = ''
    now.value = Date.now()
    show(account.stage === 'idle' ? 'phone' : account.stage)
    if (action === 'resend-code') toast.info('已重新发送登录验证码')
  } catch (reason) {
    if (signal.aborted) return
    error.value = reason instanceof Error ? reason.message : '登录失败，请稍后重试'
    if (action === 'sign-in') {
      code.value = password.value = ''
      if (stage.value === 'code') {
        badCode.value = true
        shakeKey.value++
      }
    }
  } finally {
    busy.value = ''
    focusInput()
  }
}
function signIn() {
  if (stage.value === 'code' ? code.value.length === codeLength.value : password.value) void submit('sign-in')
}
onMounted(focusInput)
onBeforeUnmount(() => {
  lifecycle.abort()
  window.clearInterval(timer)
})
</script>

<template>
  <FloatingDialog class="tg-login-dialog" title="登录 Telegram" close-label="关闭 Telegram 登录" mobile-presentation="dialog" restore-unexpected-close :before-dismiss="beforeDismiss" @close="emit('close', !!busy)">
    <template v-if="stage === 'code' || stage === 'password'" #toolbar-leading>
      <button type="button" class="login-back" :disabled="!!busy" @click="show(stage === 'password' && !status.maskedPhone ? 'qr' : 'phone')">
        <IconArrowLeft :size="17" aria-hidden="true" />返回
      </button>
    </template>
    <div class="tg-login-stage" :data-stage="stage">
      <div class="tg-login-body">
        <SegmentedControl v-if="stage === 'qr' || stage === 'phone'" class="tg-method-seg" label="登录方式" density="compact" :options="methods" :model-value="stage" :disabled="!!busy" @change="show" />
        <div v-if="stage === 'qr'" class="qr-panel">
          <div class="qr-frame" :class="{ 'is-error': !!error }">
            <div v-if="error" class="qr-retry">
              <p role="alert" class="login-error">{{ error }}</p>
              <button type="button" class="login-link" @click="retry++"><IconRefresh :size="15" aria-hidden="true" />重新生成二维码</button>
            </div>
            <img v-else-if="qrImage && (!qrExpires || qrSeconds)" :src="qrImage" alt="Telegram 登录二维码" width="160" height="160" />
            <span v-else role="status" class="qr-loading"><IconLoader2 class="motion-safe:animate-spin" :size="22" aria-hidden="true" />正在生成二维码</span>
          </div>
          <p class="qr-time">
            <template v-if="!error && qrSeconds">
              <span class="qr-pulse" aria-hidden="true" />等待手机确认（{{ qrSeconds }} 秒后自动刷新）
            </template>
          </p>
          <ol class="qr-guide" aria-label="扫码步骤">
            <li><span class="guide-num" aria-hidden="true">1</span><span>打开手机端 Telegram 应用</span></li>
            <li><span class="guide-num" aria-hidden="true">2</span><span>进入「设置 / 设备 / 连接桌面设备」</span></li>
            <li><span class="guide-num" aria-hidden="true">3</span><span>对准上方二维码扫码确认授权</span></li>
          </ol>
        </div>
        <form v-else class="login-form" :aria-busy="!!busy" @submit.prevent="stage === 'phone' ? submit('send-code') : signIn()">
          <div class="login-heading">
            <span class="brand"><IconLock v-if="stage === 'password'" :size="24" aria-hidden="true" /><IconBrandTelegram v-else :size="25" aria-hidden="true" /></span>
            <h3>{{ stage === 'phone' ? '手机号登录' : stage === 'code' ? '输入登录验证码' : '输入二步验证密码' }}</h3>
            <p v-if="stage === 'phone'">输入 Telegram 绑定的手机号，支持直接粘贴完整号码。</p>
            <template v-else-if="stage === 'code'">
              <p>{{ status.maskedPhone ? '验证码已发送至 ' + status.maskedPhone : '请查看 Telegram 发送的登录验证码。' }}</p>
              <span v-if="status.codeDelivery" class="delivery"><IconMessageCircle :size="13" aria-hidden="true" />{{ deliveryNames[status.codeDelivery] }}</span>
            </template>
            <p v-else>此账号已启用 Telegram 云密码保护，请输入二步验证密码。</p>
          </div>
          <div class="login-fields">
            <template v-if="stage === 'phone'">
              <div ref="phoneGroup" class="phone-composite" :class="{ 'is-invalid': touched && !!phoneError }" @focusout="leavePhoneGroup">
                <div class="phone-dial">
                  <span class="phone-plus" aria-hidden="true">+</span>
                  <input class="phone-dial-input" type="text" inputmode="numeric" aria-label="国家或地区区号" maxlength="4" :value="dialCode" :disabled="!!busy"
                    placeholder="86" @input="editDial" />
                </div>
                <span class="phone-divider" aria-hidden="true" />
                <input ref="phoneInput" class="phone-number-input" type="tel" inputmode="tel" aria-label="手机号" autocomplete="tel" :value="phone" :disabled="!!busy"
                  placeholder="请输入手机号" aria-describedby="tg-phone-help" :aria-invalid="touched && !!phoneError" @input="editPhone" />
                <span class="phone-region">{{ regionName }}</span>
              </div>
              <p v-if="touched && phoneError" id="tg-phone-help" role="alert" class="login-error">{{ phoneError }}</p>
              <p v-else id="tg-phone-help" class="field-help">{{ !phoneError ? '将发送至 ' + fullPhone : '可直接敲区号，或粘贴含 +区号 的完整号码' }}</p>
              <div class="dial-chips" role="group" aria-label="常用国家或地区区号">
                <button v-for="codeItem in quickDialCodes" :key="codeItem" type="button" class="dial-chip"
                  :class="{ active: dialCode === codeItem }" :disabled="!!busy" @mousedown.prevent @click="pickDial(codeItem)">
                  +{{ codeItem }} {{ countries[codeItem] }}
                </button>
              </div>
            </template>
            <template v-else-if="stage === 'code'">
              <OtpCodeInput ref="otp" v-model="code" :length="codeLength" :disabled="!!busy" :invalid="badCode" :shake-key="shakeKey"
                @update:model-value="badCode = false; error = ''" @complete="signIn" />
              <div class="otp-resend-row">
                <span>没有收到验证码？</span>
                <button class="login-link resend" type="button" :disabled="!!busy || resendSeconds > 0" @click="submit('resend-code')">
                  {{ busy === 'resend-code' ? '正在发送' : resendSeconds ? resendSeconds + ' 秒后可重新发送' : '重新发送验证码' }}
                </button>
              </div>
            </template>
            <template v-else>
              <div class="password-field">
                <input ref="passwordInput" v-model="password" class="login-input" :type="reveal ? 'text' : 'password'" aria-label="二步验证密码"
                  placeholder="输入 Telegram 云密码" autocomplete="off" :disabled="!!busy" @input="error = ''" />
                <button type="button" :aria-label="reveal ? '隐藏密码' : '显示密码'" @click="reveal = !reveal">
                  <IconEyeOff v-if="reveal" :size="18" aria-hidden="true" /><IconEye v-else :size="18" aria-hidden="true" />
                </button>
              </div>
              <p v-if="status.passwordHint" class="field-help">密码提示：{{ status.passwordHint }}</p>
            </template>
            <p v-if="error" role="alert" class="login-error">{{ error }}</p>
          </div>
          <div class="login-actions">
            <button type="submit" class="login-submit" :disabled="!!busy || (stage === 'phone' ? !!phoneError : stage === 'code' ? code.length !== codeLength : !password)">
              {{ busy === 'send-code' ? '正在发送' : busy === 'sign-in' ? '正在验证' : stage === 'phone' ? '发送验证码' : stage === 'code' ? '验证并登录' : '完成登录' }}
            </button>
            <div v-if="stage === 'code'" class="login-links">
              <button type="button" class="login-link muted" :disabled="!!busy" @click="show('phone')">修改手机号</button>
              <span class="link-sep" aria-hidden="true" />
              <button type="button" class="login-link muted" :disabled="!!busy" @click="show('qr')">改用扫码登录</button>
            </div>
            <div v-else-if="stage === 'phone' && status.stage !== 'idle'" class="login-links">
              <button type="button" class="login-link" :disabled="!!busy" @click="show(status.stage)">继续上次验证</button>
            </div>
          </div>
        </form>
      </div>
      <p class="login-trust">
        <IconShieldLock :size="14" aria-hidden="true" />
        <span>{{ stage === 'qr' ? '登录会话加密存储于本地，不会上传第三方' : '验证码与二步验证密码仅用于本次授权，不会被系统保存' }}</span>
      </p>
    </div>
  </FloatingDialog>
</template>

<style scoped>
:global(dialog.floating-dialog.tg-login-dialog[open]) {
  width: min(440px, calc(100vw - 24px));
  border-radius: 24px;
  border: 1px solid rgb(226 232 240 / .95);
  background: #ffffff;
  box-shadow: 0 24px 60px -16px rgb(15 23 42 / .2), 0 4px 16px -4px rgb(15 23 42 / .06);
}
:global(.dark dialog.floating-dialog.tg-login-dialog[open]) {
  border-color: rgb(30 41 59);
  background: #111827;
  box-shadow: 0 28px 64px -14px rgb(0 0 0 / .65);
}
.tg-login-dialog :deep(.floating-dialog-toolbar) { padding-top: 12px; padding-bottom: 4px; }
.tg-login-dialog :deep(.floating-dialog-body) { padding-top: 4px; padding-bottom: 18px; }
.tg-login-stage {
  display: flex; flex-direction: column; justify-content: space-between; gap: 14px;
  min-height: 452px; text-align: center; color: rgb(var(--content-primary));
}
.tg-login-body {
  display: flex; flex: 1; flex-direction: column; align-items: center;
  width: 100%; min-width: 0;
}
.tg-method-seg { display: flex; width: 100%; max-width: 312px; margin-bottom: 14px; border-radius: 999px; }
.tg-method-seg :deep(.segmented-control-indicator) { border-radius: 999px; }
.tg-method-seg :deep(.segmented-control-option) { flex: 1 1 0; border-radius: 999px; }

.qr-panel {
  display: flex; flex: 1; flex-direction: column; align-items: center; justify-content: center;
  gap: 14px; width: 100%; padding-inline: 4px;
}
.qr-frame {
  position: relative; display: grid; place-items: center;
  width: 184px; height: 184px; padding: 12px;
  border-radius: 20px; background: #ffffff;
  border: 1px solid rgb(226 232 240 / .95);
  box-shadow: 0 8px 24px -8px rgb(15 23 42 / .1), 0 2px 6px rgb(15 23 42 / .04);
}
.qr-frame.is-error {
  width: 100%; max-width: 312px; height: 184px;
  background: rgb(var(--surface-hover) / .55);
  border-color: rgb(var(--line-default)); box-shadow: none;
}
.qr-frame img { display: block; width: 160px; height: 160px; border-radius: 10px; background: #ffffff; }
.qr-loading { display: grid; justify-items: center; gap: 8px; font-size: 12px; color: #64748b; }
.qr-retry { display: grid; justify-items: center; gap: 10px; padding: 8px; }
.qr-time {
  display: inline-flex; align-items: center; justify-content: center; gap: 7px;
  min-height: 20px; font-size: 12px; font-variant-numeric: tabular-nums;
  @apply text-slate-500 dark:text-slate-400;
}
.qr-pulse {
  width: 7px; height: 7px; border-radius: 50%; background: #2563eb;
  animation: tg-qr-pulse 1.6s ease-in-out infinite;
}
@keyframes tg-qr-pulse { 0%, 100% { opacity: 1; transform: scale(1); } 50% { opacity: .4; transform: scale(.82); } }
@media (prefers-reduced-motion: reduce) { .qr-pulse { animation: none; } }

.qr-guide {
  display: grid; gap: 9px; width: 100%; max-width: 312px; padding: 2px 0 0;
  list-style: none; text-align: left; font-size: 12.5px; line-height: 1.5;
  @apply text-slate-600 dark:text-slate-300;
}
.qr-guide li { display: flex; align-items: flex-start; gap: 10px; }
.guide-num {
  @apply bg-blue-50 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300;
  display: grid; place-items: center; flex: none;
  width: 19px; height: 19px; margin-top: 1px; border-radius: 50%;
  font-size: 11px; font-weight: 600; font-variant-numeric: tabular-nums;
}

.login-form {
  display: flex; flex: 1; flex-direction: column; justify-content: center;
  gap: 20px; width: 100%; max-width: 360px; padding: 4px 4px 0;
}
.login-heading, .login-fields, .login-actions { width: 100%; min-width: 0; overflow-wrap: anywhere; }
.brand {
  @apply bg-blue-50 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300;
  display: inline-grid; place-items: center; width: 50px; height: 50px; border-radius: 50%;
}
h3 { font-size: 20px; line-height: 1.35; font-weight: 600; letter-spacing: -.02em; }
.login-heading h3 { margin: 12px 0 6px; }
.login-heading p, .field-help { @apply text-slate-500 dark:text-slate-400; font-size: 12.5px; line-height: 1.6; }
.delivery {
  @apply bg-blue-50 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300;
  display: inline-flex; align-items: center; gap: 5px;
  margin-top: 10px; padding: 4px 11px; border-radius: 999px; font-size: 11.5px; font-weight: 500;
}

/* 一体化区号与手机号复合输入条 */
.phone-composite {
  @apply border-slate-200 bg-slate-50/80 dark:border-slate-700 dark:bg-slate-950/70;
  display: flex; align-items: center; width: 100%; min-height: 48px;
  border-width: 1.5px; border-style: solid; border-radius: 14px;
  transition: border-color .16s ease, box-shadow .16s ease, background-color .16s ease;
}
.phone-composite:focus-within {
  @apply bg-white dark:bg-slate-950;
  border-color: #2563eb;
  box-shadow: 0 0 0 3.5px rgb(37 99 235 / .14);
}
.phone-composite.is-invalid {
  @apply border-red-500 dark:border-red-400;
  box-shadow: 0 0 0 3px rgb(239 68 68 / .12);
}
.phone-dial {
  display: inline-flex; align-items: center; flex: none;
  padding: 0 6px 0 13px; height: 44px;
}
.phone-plus { @apply text-slate-400 dark:text-slate-500; font-size: 15px; font-weight: 600; margin-right: 1px; user-select: none; }
.phone-dial-input {
  @apply text-slate-900 placeholder:text-slate-400 dark:text-slate-50 dark:placeholder:text-slate-500;
  width: 42px; height: 100%; border: 0; background: transparent; outline: none;
  font-size: 15px; font-weight: 600; font-variant-numeric: tabular-nums;
}
.phone-divider { @apply bg-slate-200 dark:bg-slate-700; flex: none; width: 1px; height: 22px; }
.phone-number-input {
  @apply text-slate-900 placeholder:text-slate-400 dark:text-slate-50 dark:placeholder:text-slate-500;
  flex: 1; min-width: 0; height: 44px; padding: 0 8px 0 12px; border: 0; background: transparent;
  outline: none; font-size: 15px; font-variant-numeric: tabular-nums;
}
.phone-region {
  @apply bg-slate-200/70 text-slate-600 dark:bg-slate-800 dark:text-slate-300;
  flex: none; margin-right: 10px; padding: 2px 8px; border-radius: 999px;
  font-size: 11px; font-weight: 500; white-space: nowrap;
}
.dial-chips {
  display: flex; flex-wrap: wrap; align-items: center; justify-content: center; gap: 6px;
  margin-top: 10px;
}
.dial-chip {
  @apply border-slate-200 bg-white text-slate-500 hover:border-blue-400 hover:text-blue-600 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-400 dark:hover:border-blue-500 dark:hover:text-blue-300;
  padding: 3px 9px; border-width: 1px; border-style: solid; border-radius: 999px;
  font-size: 11px; line-height: 1.5; transition: border-color .15s, color .15s, background-color .15s;
}
.dial-chip.active {
  @apply border-blue-200 bg-blue-50 text-blue-600 dark:border-blue-500/40 dark:bg-blue-500/15 dark:text-blue-300;
  font-weight: 500;
}

.login-input {
  @apply border-slate-200 bg-slate-50/80 text-slate-900 placeholder:text-slate-400 dark:border-slate-700 dark:bg-slate-950/70 dark:text-slate-50 dark:placeholder:text-slate-500;
  min-width: 0; width: 100%; min-height: 48px; padding: 10px 14px;
  border-width: 1.5px; border-style: solid; border-radius: 14px; outline: none; font-size: 15px;
  transition: border-color .16s ease, box-shadow .16s ease, background-color .16s ease;
}
.login-input:focus {
  @apply bg-white dark:bg-slate-950;
  border-color: #2563eb; box-shadow: 0 0 0 3.5px rgb(37 99 235 / .14);
}
.field-help, .login-error { margin-top: 10px; font-size: 12px; }
.login-error { @apply text-red-600 dark:text-red-300; overflow-wrap: anywhere; }
.otp-resend-row {
  @apply text-slate-500 dark:text-slate-400;
  display: flex; align-items: center; justify-content: center; flex-wrap: wrap; gap: 4px;
  margin-top: 14px; font-size: 12px;
}
.password-field { position: relative; }
.password-field input { padding-right: 46px; }
.password-field button {
  position: absolute; inset: 0 2px 0 auto; display: grid; width: 42px; place-items: center;
  border-radius: 10px; color: rgb(var(--content-secondary));
}
.password-field button:hover { color: rgb(var(--content-primary)); }
.login-submit {
  width: 100%; min-height: 46px; padding: 10px 18px; border-radius: 999px;
  background: #2563eb; color: #ffffff; font-size: 14.5px; font-weight: 600;
  box-shadow: 0 4px 12px rgb(37 99 235 / .22);
  transition: background-color .15s ease, box-shadow .15s ease, opacity .15s ease;
}
.login-submit:hover:not(:disabled) { background: #1d4ed8; box-shadow: 0 6px 16px rgb(37 99 235 / .28); }
.login-submit:disabled { opacity: .45; box-shadow: none; cursor: default; }
.login-links { display: flex; align-items: center; justify-content: center; gap: 12px; margin-top: 10px; }
.link-sep { @apply bg-slate-300 dark:bg-slate-700; width: 3px; height: 3px; border-radius: 50%; }
.login-back {
  @apply text-slate-600 hover:text-slate-900 dark:text-slate-300 dark:hover:text-slate-50;
  display: inline-flex; align-items: center; gap: 4px; min-height: 34px; padding: 0 6px;
  border-radius: 8px; font-size: 13px; font-weight: 500;
}
.login-link {
  @apply text-blue-600 dark:text-blue-300;
  display: inline-flex; align-items: center; justify-content: center; gap: 4px;
  min-height: 32px; padding: 0 4px; border-radius: 6px; font-size: 12.5px; font-weight: 500;
}
.login-link.muted { @apply text-slate-500 hover:text-blue-600 dark:text-slate-400 dark:hover:text-blue-300; font-weight: 400; }
.login-link:disabled { @apply text-slate-400 dark:text-slate-500; cursor: default; }
.resend { font-variant-numeric: tabular-nums; }
.login-trust {
  @apply border-slate-100 text-slate-400 dark:border-slate-800 dark:text-slate-500;
  display: flex; align-items: center; justify-content: center; gap: 6px;
  padding-top: 12px; border-top-width: 1px; border-top-style: solid;
  font-size: 11px; line-height: 1.5;
}
.login-trust svg { flex: none; }
button:focus-visible { outline: 2px solid #2563eb; outline-offset: 2px; }
@media (max-width: 639px) {
  .tg-login-stage { min-height: 430px; }
  .login-form { padding-inline: 0; }
  .login-link, .login-back { min-height: 40px; }
  .phone-dial-input, .phone-number-input, .login-input { font-size: 16px; }
}
</style>
