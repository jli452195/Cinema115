<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { IconCloudDownload, IconFile } from '@tabler/icons-vue'
import SelectMenu from './SelectMenu.vue'
import type { useTelegramFileActions } from '../composables/useTelegramFileActions'

type TelegramFileActions = ReturnType<typeof useTelegramFileActions>

const props = defineProps<{
  actions: TelegramFileActions
  disabled: boolean
  alignStart?: boolean
  showHints?: boolean
}>()

const emit = defineEmits<{ settings: [] }>()

const outputLabel = computed(() => props.actions.targets.value.find(target => target.value === props.actions.targetID.value)?.label)
const cloudTargetLabel = computed(() => props.actions.cloudTarget.target.value?.name)
const cloudSingleLocked = computed(() =>
  props.actions.cloudTarget.targets.value.length === 1
  && !!props.actions.cloudTarget.selectedID.value
  && !props.actions.cloudTarget.reconfirmMessage.value,
)
const strmSingleLocked = computed(() => props.actions.targets.value.length === 1 && !!props.actions.targetID.value)
</script>

<template>
  <div class="ed-target-controls" :class="{ 'is-start': alignStart }">
    <span v-if="actions.cloudTarget.loading.value && !actions.cloudTarget.loaded.value" class="ed-target-static">
      <IconCloudDownload :size="15" aria-hidden="true" /><span class="ed-target-prefix">云下载</span><span>读取中…</span>
    </span>
    <button
      v-else-if="actions.cloudTarget.error.value"
      type="button"
      class="ed-target-action is-error"
      :disabled="disabled || actions.cloudTarget.loading.value"
      :title="actions.cloudTarget.error.value"
      @click="actions.cloudTarget.load()"
    >
      <IconCloudDownload :size="15" aria-hidden="true" /><span>云下载目录重试</span>
    </button>
    <span v-else-if="cloudSingleLocked" class="ed-target-static" :title="actions.cloudTarget.target.value?.targetPath">
      <IconCloudDownload :size="15" aria-hidden="true" /><span class="ed-target-prefix">云下载到</span><span class="ed-target-value">{{ cloudTargetLabel }}</span>
    </span>
    <SelectMenu
      v-else-if="actions.cloudTarget.targets.value.length"
      class="ed-target-menu"
      :class="{ 'needs-attention': !!actions.cloudTarget.reconfirmMessage.value }"
      :model-value="actions.cloudTarget.selectedID.value"
      :options="actions.cloudTarget.options.value"
      :placeholder="actions.cloudTarget.reconfirmMessage.value ? '请重新确认' : '请选择'"
      label="云下载目标目录"
      density="compact"
      :menu-min-width="196"
      :disabled="disabled || actions.cloudTarget.loading.value"
      :title="actions.cloudTarget.target.value?.targetPath || '选择云下载目录'"
      @update:model-value="actions.cloudTarget.select"
    >
      <template #trigger>
        <span class="ed-target-trigger">
          <IconCloudDownload :size="15" aria-hidden="true" />
          <span class="ed-target-prefix">云下载到</span>
          <span class="ed-target-value">{{ cloudTargetLabel || (actions.cloudTarget.reconfirmMessage.value ? '请重新确认' : '请选择') }}</span>
        </span>
      </template>
    </SelectMenu>
    <RouterLink v-else to="/115/cloud-download" class="ed-target-action" @click="emit('settings')">
      <IconCloudDownload :size="15" aria-hidden="true" /><span>配置云下载目录</span>
    </RouterLink>

    <span v-if="actions.loading.value && !actions.targets.value.length" class="ed-target-static">
      <IconFile :size="15" aria-hidden="true" /><span class="ed-target-prefix">ED2K STRM</span><span>读取中…</span>
    </span>
    <button
      v-else-if="actions.setupError.value"
      type="button"
      class="ed-target-action is-error"
      :disabled="disabled"
      :title="actions.setupError.value"
      @click="actions.loadTargets()"
    >
      <IconFile :size="15" aria-hidden="true" /><span>ED2K STRM 重试</span>
    </button>
    <span v-else-if="strmSingleLocked" class="ed-target-static" :title="outputLabel">
      <IconFile :size="15" aria-hidden="true" /><span class="ed-target-prefix">ED2K STRM 到</span><span class="ed-target-value">{{ outputLabel }}</span>
    </span>
    <SelectMenu
      v-else-if="actions.targets.value.length"
      v-model="actions.targetID.value"
      class="ed-target-menu"
      :options="actions.targets.value"
      placeholder="请选择"
      label="ED2K STRM 输出目录"
      density="compact"
      :menu-min-width="196"
      :disabled="disabled || actions.loading.value"
      :title="outputLabel || '选择 ED2K STRM 输出目录'"
    >
      <template #trigger>
        <span class="ed-target-trigger">
          <IconFile :size="15" aria-hidden="true" />
          <span class="ed-target-prefix">ED2K STRM 到</span>
          <span class="ed-target-value">{{ outputLabel || '请选择' }}</span>
        </span>
      </template>
    </SelectMenu>
    <RouterLink v-else to="/115/ed2k-strm" class="ed-target-action" @click="emit('settings')">
      <IconFile :size="15" aria-hidden="true" /><span>配置 ED2K STRM</span>
    </RouterLink>
  </div>
  <template v-if="showHints">
    <p v-if="actions.cloudTarget.reconfirmMessage.value" role="status" class="ed-target-hint is-warning">{{ actions.cloudTarget.reconfirmMessage.value }}</p>
    <p v-if="actions.cloudTarget.error.value" role="alert" class="ed-target-hint is-error">{{ actions.cloudTarget.error.value }}</p>
    <p v-if="actions.setupError.value" role="status" class="ed-target-hint is-error">{{ actions.setupError.value }}</p>
  </template>
</template>

<style scoped>
.ed-target-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; margin-left: auto; min-width: 0; }
.ed-target-controls.is-start { margin-left: 0; }
.ed-target-menu { max-width: 220px; }
.ed-target-controls :deep(.ed-target-menu .select-menu-control) { min-height: 32px; padding: 4px 10px; gap: 5px; border: 0; border-radius: 999px; background: transparent; color: var(--search-dialog-text); font-size: 12px; font-weight: 500; line-height: 18px; box-shadow: none; transform: none; }
.ed-target-controls :deep(.ed-target-menu .select-menu-control:hover:not(:disabled)) { background: var(--search-dialog-secondary-hover); box-shadow: none; transform: none; }
.ed-target-controls :deep(.ed-target-menu .select-menu-control[aria-expanded="true"]) { background: var(--search-dialog-action-background); color: var(--search-dialog-primary); }
.ed-target-controls :deep(.ed-target-menu.needs-attention .select-menu-control) { background: rgb(217 119 6 / .12); color: #b45309; }
.dark .ed-target-controls :deep(.ed-target-menu.needs-attention .select-menu-control) { color: #fcd34d; }
.ed-target-trigger, .ed-target-static, .ed-target-action { display: inline-flex; align-items: center; gap: 5px; min-width: 0; }
.ed-target-static, .ed-target-action { max-width: 220px; min-height: 32px; padding: 4px 8px; border-radius: 999px; font-size: 12px; line-height: 18px; color: var(--search-dialog-text); }
.ed-target-action { color: var(--search-dialog-primary); text-decoration: none; white-space: nowrap; transition: background-color .15s ease; }
.ed-target-action.is-error { color: #b91c1c; }
.dark .ed-target-action.is-error { color: #fca5a5; }
.ed-target-prefix { flex: none; color: var(--search-dialog-muted); font-size: 11px; font-weight: 400; }
.ed-target-value { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.ed-target-trigger svg, .ed-target-static svg, .ed-target-action svg { flex: none; color: var(--search-dialog-primary); }
.ed-target-action.is-error svg { color: inherit; }
.ed-target-hint { margin: 2px 0 6px; font-size: 12px; line-height: 1.5; }
.ed-target-hint.is-warning { color: #b45309; }
.dark .ed-target-hint.is-warning { color: #fcd34d; }
.ed-target-hint.is-error { color: #b91c1c; }
.dark .ed-target-hint.is-error { color: #fca5a5; }
button:disabled { opacity: .45; cursor: default; }
@media (hover: hover) {
  .ed-target-action:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); }
}
@media (max-width: 639px) {
  .ed-target-controls { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); width: 100%; margin-left: 0; gap: 0; border: 1px solid var(--search-dialog-card-border); border-radius: 12px; background: var(--search-dialog-card); overflow: clip; }
  .ed-target-controls > :nth-child(2) { border-left: 1px solid var(--search-dialog-card-border); }
  .ed-target-menu, .ed-target-static, .ed-target-action { width: 100%; max-width: none; }
  .ed-target-controls :deep(.ed-target-menu .select-menu-control), .ed-target-static, .ed-target-action { min-height: 44px; padding: 6px 10px; border-radius: 0; background: transparent; font-size: 12px; }
}
@media (max-width: 359px) {
  .ed-target-controls :deep(.ed-target-menu .select-menu-control), .ed-target-static, .ed-target-action { padding-inline: 7px; font-size: 11px; }
}
@media (prefers-reduced-motion: reduce) {
  .ed-target-action { transition: none; }
}
</style>
