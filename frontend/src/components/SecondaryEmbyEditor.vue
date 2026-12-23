<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, onUnmounted, ref, useId } from 'vue'
import { IconX } from '@tabler/icons-vue'
import { createDialogLifecycle } from '../lib/dialog-lifecycle'
import type { SecondaryEmbyView } from '../types/embySecondary'
import SecondaryEmbyFields from './SecondaryEmbyFields.vue'
import ConfirmCard from './ConfirmCard.vue'

defineProps<{ token: string; occupied: number[] }>()
const emit = defineEmits<{ close: []; saved: [items: SecondaryEmbyView[], id: string] }>()
const fields = ref<InstanceType<typeof SecondaryEmbyFields>>()
const dirty = computed(() => !!fields.value?.dirty)
const busy = computed(() => !!fields.value?.busy)
defineExpose({ dirty, busy })
const modal = createDialogLifecycle()
const dialog = ref<HTMLDialogElement>(), closeButton = ref<HTMLButtonElement>()
const confirmation = ref<InstanceType<typeof ConfirmCard>>()
const discard = ref(false), titleId = useId()

async function close() {
  if (busy.value) return
  if (!dirty.value) { emit('close'); return }
  discard.value = !discard.value
  await nextTick()
  if (discard.value) confirmation.value?.focusCancel()
  else closeButton.value?.focus()
}
function revealInvalid(event: Event) {
  const details = event.target instanceof HTMLElement && event.target.closest('details')
  if (details) details.open = true
}
// 只有按下和抬起都在遮罩上才关闭，避免选中文本时误触。
let backdrop = false
function outside(event: MouseEvent) {
  if (event.target !== dialog.value || !dialog.value) return false
  const rect = dialog.value.getBoundingClientRect()
  return event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom
}
function click(event: MouseEvent) {
  if (backdrop && outside(event)) void close()
  backdrop = false
}
onMounted(() => { modal.acquire(); dialog.value?.showModal() })
onBeforeUnmount(() => dialog.value?.close())
onUnmounted(() => modal.release())
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" class="proxy-ui proxy-dialog secondary-editor" :aria-labelledby="titleId"
      @cancel.prevent="close" @pointerdown="backdrop = outside($event)" @click="click">
      <form @submit.prevent="!discard && !busy && fields?.save()" @invalid.capture="revealInvalid">
        <header class="proxy-dialog-head">
          <div>
            <h2 :id="titleId">添加副 Emby</h2>
            <p class="proxy-help">独立 302 端口与加密 API 密钥，可跨服关联主成员共享 115。</p>
          </div>
          <button ref="closeButton" type="button" class="proxy-quiet-button" aria-label="关闭副 Emby 设置" :disabled="busy" @click="close">
            <IconX :size="18" aria-hidden="true" />
          </button>
        </header>
        <div class="proxy-dialog-body" :inert="discard">
          <fieldset class="proxy-fields" :disabled="busy">
            <SecondaryEmbyFields ref="fields" :token="token" :occupied="occupied" @saved="(list, id) => emit('saved', list, id)" />
          </fieldset>
        </div>
        <footer class="proxy-dialog-foot">
          <ConfirmCard v-if="discard" ref="confirmation" message="有未保存的副 Emby 设置，是否放弃修改？" confirm-label="放弃并关闭" @cancel="close" @confirm="emit('close')" />
          <div v-else class="proxy-footer-actions">
            <button type="button" class="proxy-refresh-button" :disabled="busy" @click="close">取消</button>
            <button type="submit" class="proxy-button" :disabled="busy || fields?.blocked">保存副 Emby</button>
          </div>
        </footer>
      </form>
    </dialog>
  </Teleport>
</template>
