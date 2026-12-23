<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import type { SecondaryEmbyView } from '../types/embySecondary'
import ConfirmCard from './ConfirmCard.vue'
import EmbyCardHeader from './EmbyCardHeader.vue'
import SecondaryEmbyFields from './SecondaryEmbyFields.vue'

const props = defineProps<{ token: string; item: SecondaryEmbyView; occupied: number[]; disabled: boolean; missing: boolean }>()
const emit = defineEmits<{ saved: [list: SecondaryEmbyView[]]; remove: []; clear: []; dismiss: [] }>()
const fields = ref<InstanceType<typeof SecondaryEmbyFields>>()
const confirmation = ref<InstanceType<typeof ConfirmCard>>()
const trigger = ref<HTMLButtonElement>()
const deleting = ref(false)
const dirty = computed(() => !!fields.value?.dirty)
const busy = computed(() => !!fields.value?.busy)
const locked = computed(() => busy.value || props.disabled)
async function confirm(open: boolean) {
  if (locked.value) return
  deleting.value = open
  await nextTick()
  if (open) confirmation.value?.focusCancel()
  else trigger.value?.focus()
}
function revealInvalid(event: Event) {
  const details = event.target instanceof HTMLElement && event.target.closest('details')
  if (details) details.open = true
}
defineExpose({ busy, dirty, id: computed(() => props.item.id) })
</script>

<template>
  <article class="proxy-card proxy-server" :aria-label="item.name" :data-server-id="item.id" @keydown.esc="deleting && confirm(false)">
    <EmbyCardHeader :name="item.name" :tag="'副服 · 已关联 ' + item.bindingCount + ' 人'" :title="item.serverName"
      :listening="item.listening" :error="item.error" :port="item.proxyPort" :pending="missing ? '已移除' : undefined" />
    <form @submit.prevent="!locked && !deleting && !missing && fields?.save()" @invalid.capture="revealInvalid">
      <fieldset class="proxy-fields" :disabled="locked || deleting || missing">
        <p v-if="missing" role="alert" class="proxy-pending">此副服已从服务器列表移除，保留的草稿无法提交。</p>
        <p v-else-if="item.error" role="alert" class="proxy-error">{{ item.error }}</p>
        <SecondaryEmbyFields ref="fields" :item="item" :token="token" :occupied="occupied" @saved="list => emit('saved', list)" />
      </fieldset>
      <footer class="proxy-server-foot">
        <button v-if="missing" type="button" class="proxy-quiet-button" :disabled="locked" @click="emit('dismiss')">放弃草稿</button>
        <ConfirmCard v-else-if="deleting" ref="confirmation" autofocus
          :message="`确认删除“${item.name}”？将${item.bindingCount ? '同步解除 ' + item.bindingCount + ' 个本地跨服关联并' : ''}停止 302 监听，不会删除该 Emby 中的账号。`"
          cancel-label="取消" confirm-label="确认删除" :cancel-disabled="locked" :confirm-disabled="locked" @cancel="confirm(false)" @confirm="emit('remove')" />
        <template v-else>
          <div class="flex">
            <button type="button" class="proxy-quiet-button" :disabled="locked || !item.listening" @click="emit('clear')">清缓存</button>
            <button ref="trigger" type="button" class="proxy-quiet-button danger" :disabled="locked" @click="confirm(true)">删除</button>
          </div>
          <div class="proxy-footer-actions">
            <button v-if="dirty || fields?.stale" type="button" class="proxy-quiet-button" :disabled="locked" @click="fields?.reset()">还原</button>
            <button type="submit" class="proxy-button" :disabled="locked || fields?.blocked">{{ fields?.needsApply && !dirty ? '重新应用' : '保存' }}</button>
          </div>
        </template>
      </footer>
    </form>
  </article>
</template>
