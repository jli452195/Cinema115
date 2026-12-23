<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { IconPencil } from '@tabler/icons-vue'

const props = defineProps<{ label: string; note?: string; disabled: boolean; save: (note: string) => Promise<boolean> }>()
const editing = ref(false), draft = ref('')
const input = ref<HTMLInputElement>(), trigger = ref<HTMLButtonElement>()
const dirty = computed(() => editing.value && draft.value.trim() !== (props.note || ''))

async function edit() {
  draft.value = props.note || ''
  editing.value = true
  await nextTick()
  input.value?.select()
}
function cancel() {
  editing.value = false
  void nextTick(() => trigger.value?.focus({ preventScroll: true }))
}
async function submit() {
  if (!props.disabled && (!dirty.value || await props.save(draft.value.trim()))) cancel()
}
defineExpose({ dirty, cancel })
</script>

<template>
  <span v-if="editing" class="note-edit">
    <input ref="input" v-model="draft" :aria-label="label" maxlength="40" placeholder="本地备注（选填）" :disabled="disabled"
      @keydown.enter.prevent="!$event.isComposing && submit()" @keydown.esc.stop.prevent="!disabled && cancel()" />
    <button type="button" :disabled="disabled" @click="submit">保存</button>
    <button type="button" :disabled="disabled" @click="cancel">取消</button>
  </span>
  <template v-else>
    <slot />
    <button ref="trigger" type="button" class="note-pencil" :title="label" :aria-label="label" :disabled="disabled" @click="edit">
      <IconPencil aria-hidden="true" :size="15" stroke="1.8" />
    </button>
  </template>
</template>

<style scoped>
.note-edit { display: flex; align-items: center; min-width: 0; gap: 5px; font-size: 12px; }
.note-edit input { min-width: 0; width: 132px; height: 30px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--member-blue); background: var(--member-bg); font-size: 13px; }
button { flex: none; height: 30px; padding: 0 8px; border-radius: 8px; color: var(--member-muted); cursor: pointer; font-weight: 600; }
.note-edit button:first-of-type { background: var(--member-blue); color: white; }
.note-pencil { display: grid; place-items: center; padding: 0; width: 24px; height: 24px; }
button:hover { background: var(--member-blue-soft); color: var(--member-blue-text); }
button:disabled { opacity: .5; cursor: default; }
</style>
