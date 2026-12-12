<script setup lang="ts">
import P115StatusFilters from './P115StatusFilters.vue'
import { checkTime, driveGroup } from '../utils/p115Overview'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { memberRequest } from '../types/memberPlayback'
import type { PersonalDriveStatus } from '../types/p115Accounts'

const props = defineProps<{ token: string }>()
const drives = ref<PersonalDriveStatus[]>()
const busy = ref(false), checking = ref(''), error = ref('')
const query = ref(''), onlyIssues = ref(false)
const issues = computed(() => drives.value?.filter(d => driveGroup(d) === 'issue').length || 0)
const visible = computed(() => {
  const term = query.value.trim().toLowerCase()
  return (drives.value ?? []).filter(d => (!onlyIssues.value || driveGroup(d) === 'issue') &&
    (!term || d.username.toLowerCase().includes(term)))
})
function statusText(drive: PersonalDriveStatus) {
  switch (drive.driveStatus.state) {
    case 'ready': return '正常'
    case 'pending': return '待检查'
    case 'invalid_login': return '需用户重新登录'
    case 'invalid_directory': return '需用户检查目录'
    default: return drive.driveStatus.message || '暂时无法检查'
  }
}
const lifecycle = new AbortController()

async function refresh(userId = '') {
  if (busy.value) return
  busy.value = true
  checking.value = userId
  try {
    const suffix = userId ? `/${encodeURIComponent(userId)}/check` : ''
    const signal = AbortSignal.any([lifecycle.signal, AbortSignal.timeout(15000)])
    const data = await memberRequest(props.token, signal, '/personal-drives' + suffix, userId ? {} : undefined) as { drives: PersonalDriveStatus[] }
    if (lifecycle.signal.aborted) return
    drives.value = data.drives
    error.value = ''
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '读取个人网盘状态失败'
  } finally {
    busy.value = false
    checking.value = ''
  }
}
defineExpose({ refresh, busy })
onMounted(() => void refresh())
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section class="drive-stack" aria-label="个人网盘状态">
    <p v-if="error" role="alert" class="drive-alert text-sm">{{ drives ? '显示上次成功更新的数据。' : '' }}{{ error }} <button class="drive-btn" :disabled="busy" @click="refresh()">重试</button></p>
    <p v-if="!drives && !error" role="status" class="drive-note">正在读取个人网盘状态…</p>
    <div v-if="drives && !drives.length" class="drive-panel text-center">
      <h2 class="font-semibold">暂无已绑定的个人网盘</h2>
      <p class="drive-note mt-2">用户可在个人中心绑定自己的网盘。</p>
    </div>
    <template v-if="drives?.length">
      <header class="drive-line">
        <h2 class="font-semibold">已绑定 {{ drives.length }} 位用户</h2>
        <P115StatusFilters v-if="drives.length >= 6 || issues || query || onlyIssues" v-model:query="query" v-model:only-issues="onlyIssues" :search="drives.length >= 6" :issues="issues" placeholder="搜索 Emby 用户" />
      </header>
      <div v-if="!visible.length" class="drive-panel text-center text-sm">没有匹配的个人网盘 <button class="drive-link ml-2" @click="query = ''; onlyIssues = false">清除筛选</button></div>
      <ul v-else class="drive-panel personal-list">
        <li v-for="drive in visible" :key="drive.userId">
          <div class="flex min-w-0 flex-wrap items-baseline gap-x-3">
            <strong class="break-all font-semibold">{{ drive.username || '名称待核实' }}</strong>
            <span class="drive-note" v-if="drive.vip">{{ drive.vip === 'vip' ? 'VIP' : '普通用户' }}</span>
          </div>
          <span class="drive-health" :data-state="driveGroup(drive)" :title="drive.driveStatus.checkedAt ? '上次检查：' + checkTime(drive.driveStatus.checkedAt) : ''">{{ statusText(drive) }}</span>
          <button type="button" :disabled="busy" :aria-label="'检查 ' + (drive.username || '该用户') + ' 的个人网盘'" class="drive-btn" @click="refresh(drive.userId)">{{ checking === drive.userId ? '检查中…' : '检查' }}</button>
        </li>
      </ul>
    </template>
  </section>
</template>

<style scoped>
.personal-list.drive-panel { padding-block:0; }
li { display:grid; grid-template-columns:minmax(0,1fr) minmax(0,1fr) auto; gap:6px 16px; align-items:center; padding-block:16px; font-size:14px; }
li + li { border-top:1px solid rgb(var(--line-default)); }
@media(max-width:639px){
  h2 { font-size:15px; }
  li { grid-template-columns:minmax(0,1fr) auto; }
  li button { grid-area:1/2/3; min-width:62px; }
}
</style>
