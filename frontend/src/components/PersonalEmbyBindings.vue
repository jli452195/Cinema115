<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { bindingPath, isSecondaryBinding, type BindingChange, type MemberEmbyBinding } from '../types/memberPlayback'
import { bindingServers, type SecondaryServer } from '../types/embySecondary'
import SelectMenu from './SelectMenu.vue'
import EmbyBindingRow from './EmbyBindingRow.vue'
import P115Icon from './P115Icon.vue'
import P115SidePanel from './P115SidePanel.vue'

const props = defineProps<{
  bindings?: MemberEmbyBinding[]
  secondaryServers?: SecondaryServer[]
  canAdd: boolean
  canManage: boolean
  busy: boolean
  update: (path: string, method: 'POST' | 'PATCH' | 'DELETE', body?: object) => Promise<void>
}>()
const opened = ref(false), username = ref(''), password = ref<HTMLInputElement>(), loginAllowed = ref(false)
const notice = ref(''), error = ref('')
const serverId = ref('')
const servers = computed(() => bindingServers(props.secondaryServers ?? []))
watch(serverId, () => {
  // 跨服务切换不得把前一个服务的密码和登录授权带到新地址。
  if (password.value) password.value.value = ''
  loginAllowed.value = false
  error.value = ''
})
function clearForm() {
  if (password.value) password.value.value = ''
  username.value = ''
  serverId.value = ''
  loginAllowed.value = false
  opened.value = false
  error.value = ''
}
onBeforeUnmount(clearForm)

async function submit(change?: BindingChange) {
  if (props.busy || !(change ? props.canManage : props.canAdd)) return
  error.value = ''; notice.value = ''
  try {
    if (change) {
      if (change.method === 'PATCH' && isSecondaryBinding(change.binding)) return
      await props.update(bindingPath(change.binding), change.method, change.method === 'PATCH' ? { loginAllowed: change.loginAllowed } : undefined)
      notice.value = change.method === 'PATCH' ? '已更新登录权限。' : '已解除本地关联。'
    } else {
      if (!opened.value || !username.value.trim() || !password.value?.value) return
      // 密码仅在提交时从输入框读取，发起请求即清空，不进入响应式状态。
      const pending = props.update('/bindings', 'POST', { serverId: serverId.value || undefined, username: username.value.trim(),
        password: password.value.value, loginAllowed: !serverId.value && loginAllowed.value })
      password.value.value = ''
      await pending
      clearForm()
      notice.value = '已关联 Emby 账号。'
    }
  } catch (reason) {
    error.value = reason instanceof Error ? reason.message : '关联操作失败，请重试'
  }
}
</script>

<template>
  <section class="pp-card mt-5 space-y-4" aria-label="关联 Emby 账号">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <h2 class="pp-title"><P115Icon name="users" class="text-slate-400" />关联 Emby 账号</h2>
      <button v-if="canAdd" class="pp-button" type="button" :disabled="busy" @click="opened = true; error = ''; notice = ''"><P115Icon name="plus" />添加关联账号</button>
    </div>
    <p class="pp-muted">关联其他普通 Emby 账号后，可共享当前 115 播放来源。各账号的媒体库、分级和播放权限保持独立。系统仅进行一次 Emby 登录校验，不保存密码。</p>
    <p v-if="!canAdd && canManage" class="pp-muted">当前无法新增关联。{{ bindings?.length ? '仍可修改登录权限或解除已有的关联。' : '暂无已关联账号。' }}</p>
    <div v-if="bindings?.length" class="grid min-w-0 gap-3 lg:grid-cols-2">
      <EmbyBindingRow v-for="binding in bindings" :key="bindingPath(binding)" :binding="binding" :disabled="busy" :readonly="!canManage" @change="submit" />
    </div>
    <p v-if="notice" role="status" class="text-sm text-emerald-700 dark:text-emerald-300">{{ notice }}</p>
    <p v-if="error && !opened" class="pp-error break-all" role="alert">{{ error }}</p>

    <P115SidePanel v-if="opened && canAdd" title="添加关联账号" description="输入目标服务上的普通 Emby 账号，密码仅用于本次校验。" :busy="busy" @close="clearForm">
      <form id="personal-emby-binding" class="space-y-5" autocomplete="off" @submit.prevent="submit()">
        <div v-if="secondaryServers?.length" class="pp-field">
          目标 Emby 服务器
          <SelectMenu v-model="serverId" label="目标 Emby 服务器" :options="servers" class="mt-2 w-full" :disabled="busy" />
        </div>
        <label class="pp-field">Emby 用户名<input v-model="username" class="pp-input" required autocomplete="off" :disabled="busy" /></label>
        <label class="pp-field">Emby 密码<input ref="password" class="pp-input" type="password" required autocomplete="off" :disabled="busy" /></label>
        <div>
          <label class="pp-check"><input v-model="loginAllowed" type="checkbox" :disabled="busy || !!serverId" />允许此账号登录网页个人中心</label>
          <p v-if="serverId" class="pp-muted mt-1">副 Emby 关联账号仅共享当前 115 播放来源，不可登录网页个人中心。</p>
          <p v-else class="pp-muted mt-1">勾选后对方可登录个人中心查看播放状态、网盘与子账号信息，无法修改设置。取消勾选可立即使其网页登录失效。</p>
        </div>
        <p v-if="error" class="pp-error break-all" role="alert">{{ error }}</p>
      </form>
      <template #footer>
        <button type="button" class="pp-button" :disabled="busy" @click="clearForm">取消</button>
        <button type="submit" form="personal-emby-binding" class="pp-button pp-primary flex-1" :disabled="busy || !username.trim()">{{ busy ? '正在校验…' : '确认关联' }}</button>
      </template>
    </P115SidePanel>
  </section>
</template>
