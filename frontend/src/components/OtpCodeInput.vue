<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { IconMinus } from '@tabler/icons-vue'

const props = withDefaults(defineProps<{
  modelValue: string
  length?: number
  disabled?: boolean
  invalid?: boolean
  shakeKey?: number
  label?: string
}>(), { length: 5, label: '验证码' })
const emit = defineEmits<{ 'update:modelValue': [value: string]; complete: [code: string] }>()
const count = computed(() => Math.min(8, Math.max(4, Math.trunc(props.length))))
const group = ref<HTMLElement>()
const cells = ref<string[]>([])

watch([() => props.modelValue, count], ([value, size]) => {
  if (value !== cells.value.join('') || size !== cells.value.length) {
    cells.value = Array.from({ length: size }, (_, i) => value[i] || '')
  }
}, { immediate: true })

watch(() => props.shakeKey, () => {
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
  group.value?.animate([0, -5, 4, -3, 2, 0].map(x => ({ transform: 'translateX(' + x + 'px)' })), { duration: 280 })
})

function focus(index = cells.value.indexOf('')) {
  const inputs = group.value?.querySelectorAll('input')
  const input = inputs?.[index < 0 ? count.value - 1 : index]
  input?.focus({ preventScroll: true })
  input?.select()
}
defineExpose({ focus })

function write(index: number, digits: string) {
  const start = digits.length >= count.value ? 0 : index
  const values = digits ? [...digits.slice(0, count.value - start)] : ['']
  cells.value.splice(start, values.length, ...values)
  const code = cells.value.join('')
  emit('update:modelValue', code)
  if (code.length === count.value) emit('complete', code)
  else if (digits) focus(start + values.length < count.value ? start + values.length : undefined)
  else focus(index)
}

function input(event: Event, index: number) {
  const field = event.target as HTMLInputElement
  const text = (event as InputEvent).data || field.value
  const digits = text.replace(/\D/g, '')
  if (digits || !text) write(index, digits)
  field.value = cells.value[index]
}
function paste(event: ClipboardEvent, index: number) {
  const digits = event.clipboardData?.getData('text').replace(/\D/g, '')
  if (digits) write(index, digits)
}
function backspace(index: number) {
  write(cells.value[index] ? index : Math.max(0, index - 1), '')
}
</script>

<template>
  <div ref="group" class="otp" role="group" :aria-label="label">
    <template v-for="(_, i) in cells" :key="i">
      <IconMinus v-if="count === 6 && i === 3" :size="14" class="otp-divider" aria-hidden="true" />
      <input :value="cells[i]" type="text" inputmode="numeric" :autocomplete="i === 0 ? 'one-time-code' : 'off'"
        :aria-label="label + '第 ' + (i + 1) + ' 位'" :aria-invalid="invalid" :disabled="disabled" spellcheck="false"
        @focus="($event.target as HTMLInputElement).select()" @input="input($event, i)" @paste.prevent="paste($event, i)"
        @keydown.backspace.prevent="backspace(i)" @keydown.left.prevent="focus(Math.max(0, i - 1))"
        @keydown.right.prevent="focus(Math.min(count - 1, i + 1))" />
    </template>
  </div>
</template>

<style scoped>
.otp { display: flex; align-items: center; justify-content: center; gap: clamp(6px, 2vw, 10px); min-width: 0; }
.otp-divider { flex: none; color: rgb(var(--content-secondary) / .5); }
.otp input {
  @apply border-slate-200/90 bg-white text-slate-900 dark:border-slate-700 dark:bg-slate-950/90 dark:text-slate-50;
  flex: 0 1 52px; width: 52px; min-width: 0; height: 58px; padding: 0; border-width: 1.5px; border-style: solid; border-radius: 15px;
  font: 600 23px/1 ui-sans-serif, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; font-variant-numeric: tabular-nums; text-align: center;
  outline: none; caret-color: #2563eb;
  box-shadow: 0 2px 8px rgb(15 23 42 / .05), 0 1px 2px rgb(15 23 42 / .04);
  transition: border-color .16s ease, box-shadow .16s ease, transform .14s ease;
}
.otp input:hover:not(:disabled):not(:focus) { @apply border-slate-300 dark:border-slate-500; }
.otp input:focus {
  border-color: #2563eb; border-width: 2px;
  box-shadow: 0 0 0 3.5px rgb(37 99 235 / .16), 0 4px 12px rgb(37 99 235 / .08);
  transform: translateY(-1px);
}
.otp input[aria-invalid=true] {
  @apply border-red-500 dark:border-red-400;
  box-shadow: 0 0 0 3px rgb(239 68 68 / .14);
}
@media (prefers-reduced-motion: reduce) { .otp input { transition: none; } .otp input:focus { transform: none; } }
@media (max-width: 639px) { .otp input { height: 52px; border-radius: 12px; font-size: 21px; } }
</style>
