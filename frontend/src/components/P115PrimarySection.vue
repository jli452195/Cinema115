<script setup lang="ts">
import { computed } from 'vue'
import { loginClientLabel } from '../lib/p115-login-clients'
import type { P115Account } from '../types/p115Accounts'
import { checkTime, recycleCleanIssue, spaceText } from '../utils/p115Overview'
import P115Icon from './P115Icon.vue'

const props = defineProps<{ account: P115Account; disabled: boolean; copied: boolean; check?: { state: 'checking' | 'ready' | 'invalid' | 'unavailable'; at?: Date } }>()
defineEmits<{ login: []; detect: []; copy: [] }>()
const profile = computed(() => props.account.configured ? props.account.summary : undefined)
const checked = computed(() => props.check ? props.check.at?.toISOString() : profile.value?.loginCheckedAt)
const health = computed(() => {
  if (!props.account.configured) return 'offline'
  const state = props.check?.state ?? profile.value?.loginState
  if (state && state !== 'ready') return state
  return state === 'ready' && checked.value ? 'ready' : 'unknown'
})
const labels = { offline:'未登录', checking:'正在检测…', ready:'最近检测通过', invalid:'登录失效', unavailable:'暂时无法验证', unknown:'尚未检测' }
const loginNeeded = computed(() => ['offline', 'invalid'].includes(health.value))
const showLastRecord = computed(() => health.value === 'invalid' || health.value === 'unavailable')
const quotaHint = '离线提交后自动扣减，检测登录状态可手动校准'
const recycle = computed(() => props.account.recycleClean)
const recycleIssue = computed(() => recycleCleanIssue(recycle.value))
const usage = computed(() => {
  const data = profile.value
  if (!data?.spaceKnown || !data.totalBytes || data.totalBytes < data.remainingBytes) return
  const used = data.totalBytes - data.remainingBytes
  return { total:spaceText(data.totalBytes), used:spaceText(used), percent:Math.round(used / data.totalBytes * 1000) / 10 }
})
</script>

<template>
  <section class="drive-panel primary-profile" aria-label="账号资料">
    <div class="identity">
      <div class="drive-emblem"><P115Icon name="drive" /></div>
      <div class="min-w-0">
        <h2 class="font-semibold" :class="{ 'sr-only':account.uid && account.configured }">主账号</h2>
        <button v-if="account.configured && account.uid" class="uid" :aria-label="copied ? 'UID 已复制' : '复制 UID ' + account.uid" title="点击复制 UID" @click="$emit('copy')">UID <span>{{ account.uid }}</span><P115Icon v-if="copied" name="check" /></button>
        <p v-if="account.configured" class="drive-note flex flex-wrap items-center gap-x-3">
          <span v-if="profile?.vip">{{ profile.vip === 'vip' ? 'VIP' : '普通用户' }}</span>
          <span aria-label="登录客户端">{{ loginClientLabel(account.loginClient || '') || '客户端待识别' }}</span>
        </p>
      </div>
      <slot name="menu" />
    </div>
    <div role="status" class="drive-line">
      <span class="primary-status drive-health" :data-state="health">{{ health === 'ready' && check ? '本次检测通过' : labels[health] }}</span>
      <time v-if="account.configured && checked" class="drive-note" :datetime="checked">{{ checkTime(checked) }}</time>
    </div>
    <slot />
    <div v-if="account.configured" class="storage">
      <div class="drive-line">
        <h3 class="font-semibold">存储空间<span v-if="profile?.spaceKnown && showLastRecord" class="drive-note font-normal">（上次记录）</span></h3>
        <p v-if="profile?.spaceKnown" :title="profile.checkedAt ? '资料更新于 ' + checkTime(profile.checkedAt) : ''">剩余 <strong class="font-medium">{{ spaceText(profile.remainingBytes) }}</strong></p>
        <span v-else class="drive-note">暂未获取</span>
      </div>
      <template v-if="usage">
        <progress :value="usage.percent" max="100" aria-label="空间使用率" />
        <div class="drive-line drive-note"><span>已用 {{ usage.used }} / 共 {{ usage.total }}</span><span>{{ usage.percent }}%</span></div>
      </template>
    </div>
    <div v-if="account.configured" class="storage drive-line">
      <h3 class="font-semibold">离线配额<span v-if="profile?.offlineQuotaKnown && showLastRecord" class="drive-note font-normal">（上次记录）</span></h3>
      <p v-if="profile?.offlineQuotaKnown" :title="profile.offlineQuotaCheckedAt ? `配额校准于 ${checkTime(profile.offlineQuotaCheckedAt)}（${quotaHint}）` : quotaHint">
        剩余 <strong class="font-medium tabular-nums" :class="{ 'drive-caution': (profile.offlineQuotaSurplus ?? 0) <= 0 }">{{ (profile.offlineQuotaSurplus ?? 0).toLocaleString('zh-CN') }}</strong>
        <span v-if="profile.offlineQuotaTotal && profile.offlineQuotaTotal > 0" class="drive-note tabular-nums"> / {{ profile.offlineQuotaTotal.toLocaleString('zh-CN') }}</span>
      </p>
      <span v-else class="drive-note">暂未获取</span>
    </div>
    <div v-if="recycle?.enabled || recycleIssue" class="storage drive-line">
      <h3 class="font-semibold">回收站定时清理</h3>
      <p v-if="recycleIssue" class="drive-caution">{{ recycleIssue }}</p>
      <p v-else-if="recycle" class="drive-note break-words tabular-nums">
        {{ recycle.cron }}<template v-if="recycle.nextRunAt"> · 下次 {{ checkTime(recycle.nextRunAt) }}</template>
        <template v-else-if="recycle.lastRunAt && recycle.lastStatus === 'ok'"> · 上次 {{ checkTime(recycle.lastRunAt) }} 已清空</template>
      </p>
    </div>
    <div class="primary-actions">
      <button v-if="account.configured" :disabled="disabled" :aria-busy="health === 'checking'" class="drive-btn" :class="{ 'primary-button-accent':health === 'unavailable' }" @click="$emit('detect')">{{ health === 'checking' ? '检测中…' : '检测登录状态' }}</button>
      <button :disabled="disabled" class="drive-btn" :class="{ 'primary-button-accent':loginNeeded }" @click="$emit('login')">{{ account.configured ? '重新登录' : '扫码登录' }}</button>
    </div>
  </section>
</template>

<style scoped>
.primary-profile { display:grid; gap:18px; font-size:14px; max-width:760px; }
.identity { display:grid; grid-template-columns:auto minmax(0,1fr) auto; align-items:center; gap:12px; }
.uid { display:inline-flex; align-items:center; gap:5px; font-weight:600; font-size:16px; overflow-wrap:anywhere; text-align:left; }
.storage { padding-top:18px; border-top:1px solid rgb(var(--line-default)); }
.primary-actions { display:flex; gap:12px; justify-content:flex-end; }
progress { display:block; width:100%; height:7px; margin:12px 0 9px; appearance:none; border:none; border-radius:8px; overflow:hidden; background:rgb(var(--surface-hover)); }
progress::-webkit-progress-bar { background:rgb(var(--surface-hover)); }
progress::-webkit-progress-value { background:rgb(var(--action-primary)); border-radius:8px; }
progress::-moz-progress-bar { background:rgb(var(--action-primary)); border-radius:8px; }
@media(max-width:639px){ .primary-actions button { flex:1; } }
</style>
