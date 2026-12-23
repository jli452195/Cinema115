<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import ConfirmCard from './ConfirmCard.vue'
import SettingSwitch from './SettingSwitch.vue'
import { isSecondaryBinding, type BindingChange, type MemberEmbyBinding } from '../types/memberPlayback'

const props = defineProps<{ binding: MemberEmbyBinding; disabled: boolean; readonly?: boolean; revokeOnly?: boolean }>()
const emit = defineEmits<{ change: [change: BindingChange] }>()
const secondary = computed(() => isSecondaryBinding(props.binding))
const server = computed(() => props.binding.serverName || props.binding.serverId)
const confirming = ref(false), trigger = ref<HTMLButtonElement>(), confirm = ref<InstanceType<typeof ConfirmCard>>()
async function toggleConfirmation(value: boolean) {
  confirming.value = value
  await nextTick()
  if (value) confirm.value?.focusCancel()
  else trigger.value?.focus()
}
function remove() {
  if (!confirming.value || props.disabled || props.readonly) return
  emit('change', { method: 'DELETE', binding: props.binding })
}
</script>

<template>
  <div class="min-w-0 space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-700" role="group" :aria-label="binding.embyName">
    <div class="flex flex-wrap items-center gap-2">
      <strong class="break-all text-sm font-medium text-slate-900 dark:text-slate-100">{{ binding.embyName }}</strong>
      <span v-if="binding.note" class="break-all text-xs text-slate-600 dark:text-slate-300">{{ binding.note }}</span>
      <span class="text-xs text-slate-500 dark:text-slate-400" :title="binding.embyUserId">ID {{ binding.embyUserId.slice(0, 8) }}</span>
      <span v-if="secondary" class="break-all rounded-md bg-blue-50 px-2 py-1 text-xs text-blue-700 dark:bg-blue-400/10 dark:text-blue-300">副服 {{ server }}</span>
      <span class="rounded-md bg-slate-100 px-2 py-1 text-xs text-slate-600 dark:bg-slate-800 dark:text-slate-300">{{ secondary ? '跨服仅播放' : binding.loginAllowed ? '可登录个人中心' : '仅播放' }}</span>
    </div>
    <template v-if="!readonly">
      <ConfirmCard v-if="confirming" ref="confirm" :message="secondary ? `解除副服“${server}”中“${binding.embyName}”的本地关联？将改用该副服的未关联用户策略，不会删除 Emby 账号。` : `解除与“${binding.embyName}”的本地关联？将停止共享播放来源并使关联登录失效，不会删除 Emby 账号。`"
        cancel-label="取消" confirm-label="确认解除" :confirm-disabled="disabled" :cancel-disabled="disabled"
        @cancel="toggleConfirmation(false)" @confirm="remove" />
      <div v-else class="flex flex-wrap items-center justify-between gap-x-3">
        <SettingSwitch v-if="!secondary && !revokeOnly" deferred label="允许登录个人中心" :model-value="binding.loginAllowed" :disabled="disabled"
          @update:model-value="emit('change', { method: 'PATCH', binding, loginAllowed: $event })" />
        <button v-else-if="!secondary && binding.loginAllowed" type="button" class="min-h-11 text-xs text-blue-700 disabled:opacity-50 dark:text-blue-300"
          :disabled="disabled" @click="emit('change', { method: 'PATCH', binding, loginAllowed: false })">关闭登录</button>
        <button ref="trigger" type="button" class="min-h-11 text-xs text-red-700 disabled:opacity-50 dark:text-red-300" :disabled="disabled" @click="toggleConfirmation(true)">解除关联</button>
      </div>
    </template>
  </div>
</template>
