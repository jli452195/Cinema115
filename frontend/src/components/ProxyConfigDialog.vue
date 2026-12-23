<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, onUnmounted, ref, useId } from 'vue'
import { IconX } from '@tabler/icons-vue'
import { createDialogLifecycle } from '../lib/dialog-lifecycle'
import ConfirmCard from './ConfirmCard.vue'

const props = defineProps<{
  title: string; description: string; closeLabel: string; discardMessage: string; saveLabel: string
  dirty: boolean; busy: boolean; saveDisabled?: boolean; error: string; success?: string; editorClass: string
}>()
const emit = defineEmits<{ close: []; save: [] }>()
const modal = createDialogLifecycle()
const dialog = ref<HTMLDialogElement>(), closeButton = ref<HTMLButtonElement>()
const confirmation = ref<InstanceType<typeof ConfirmCard>>()
const discard = ref(false), titleId = useId()

async function close() {
  if (props.busy) return
  if (!props.dirty) { emit('close'); return }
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
    <dialog ref="dialog" class="proxy-ui proxy-dialog" :class="editorClass" :aria-labelledby="titleId"
      @cancel.prevent="close" @pointerdown="backdrop = outside($event)" @click="click">
      <form @submit.prevent="!discard && !busy && !saveDisabled && emit('save')" @invalid.capture="revealInvalid">
        <header class="proxy-dialog-head">
          <div>
            <h2 :id="titleId">{{ title }}</h2>
            <p class="proxy-help">{{ description }}</p>
          </div>
          <button ref="closeButton" type="button" class="proxy-quiet-button" :aria-label="closeLabel" :disabled="busy" @click="close">
            <IconX :size="18" aria-hidden="true" />
          </button>
        </header>
        <div class="proxy-dialog-body" :inert="discard">
          <fieldset class="proxy-fields" :disabled="busy">
            <slot />
          </fieldset>
        </div>
        <footer class="proxy-dialog-foot">
          <ConfirmCard v-if="discard" ref="confirmation" :message="discardMessage" confirm-label="放弃并关闭" @cancel="close" @confirm="emit('close')" />
          <template v-else>
            <p v-if="error" role="alert" class="proxy-alert is-error">{{ error }}</p>
            <p v-else-if="success" class="proxy-inline-success" role="status">{{ success }}</p>
            <div class="proxy-dialog-actions">
              <slot name="leading" />
              <div class="proxy-footer-actions">
                <button type="button" class="proxy-secondary-button" :disabled="busy" @click="close">取消</button>
                <button type="submit" class="proxy-button" :disabled="busy || saveDisabled">{{ saveLabel }}</button>
              </div>
            </div>
          </template>
        </footer>
      </form>
    </dialog>
  </Teleport>
</template>
