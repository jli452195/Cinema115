<script setup lang="ts">
import { computed, ref } from 'vue'
import { IconAlertTriangle, IconCircleFilled, IconPlayerPlay } from '@tabler/icons-vue'
import P115SidePanel from '../components/P115SidePanel.vue'
import MediaQualityRetentionEditor from '../components/media-quality/MediaQualityRetentionEditor.vue'
import { buildDefaultRetentionFromSlots, scoringFocus } from '../utils/mediaQuality'
import type { MediaQualityRetentionPolicy } from '../types/mediaQuality'
import P115ActionDialog from '../components/P115ActionDialog.vue'
import MediaQualityPolicyEditor from '../components/media-quality/MediaQualityPolicyEditor.vue'
import MediaQualityPreviewPanel from '../components/media-quality/MediaQualityPreviewPanel.vue'
import { useMediaQualitySettings } from '../composables/useMediaQualitySettings'

const props = defineProps<{ token: string }>()

const {
  settings,
  draft,
  draftGeneration,
  catalog,
  loading,
  saving,
  conflict,
  error,
  notice,
  dialog,
  dirty,
  locked,
  validationIssues,
  isDraftValid,
  candidatesText,
  shareCandidates,
  comparisonKind,
  workDraft,
  parsedCandidates,
  previewInputError,
  canRunPreview,
  previewing,
  previewError,
  previewResult,
  previewUsedDraft,
  previewStale,
  save,
  requestReload,
  requestReset,
  decide,
  runPreview,
  addShareCandidate,
  removeShareCandidate,
  fillSampleCandidates,
  clearPreviewInputs,
  clearWorkFilter,
} = useMediaQualitySettings(() => props.token)

const previewOpen = ref(false)
const focusSummary = computed(() => scoringFocus(draft.value, catalog.value))
const retention = computed({
  get: () => draft.value.retention ?? buildDefaultRetentionFromSlots(draft.value.slots),
  set(value: MediaQualityRetentionPolicy) {
    // 同步旧三槽名额，保证旧版策略也能读到当前容量。
    const slots = draft.value.slots.map(slot => {
      const matched = value.slots.find(rule => rule.id === slot.id)
      return matched ? { ...slot, capacity: matched.capacity } : slot
    })
    draft.value = { ...draft.value, slots, retention: value }
  },
})

const dialogTitle = computed(() => {
  if (dialog.value === 'reset') return '恢复默认评分草稿？'
  if (dialog.value === 'reload') return conflict.value ? '放弃当前草稿并重新读取？' : '重新读取服务端配置？'
  return '放弃未保存的评分修改？'
})

const dialogBody = computed(() => {
  if (dialog.value === 'reset') {
    return '当前所有属性组权重、档位分和保留策略将替换为服务端默认草稿，点击“保存配置”后才会生效。'
  }
  if (dialog.value === 'reload') {
    return conflict.value
      ? '重新读取会拉取服务端最新版本并覆盖当前本地草稿。如仍需参考当前修改，请先取消并记录数值。'
      : '当前尚未保存的本地草稿会被服务端配置覆盖。'
  }
  return '版本评分配置仍有未保存的修改，离开当前页面后会丢失这些修改。'
})

const dialogConfirmLabel = computed(() => {
  if (dialog.value === 'reset') return '恢复默认草稿'
  if (dialog.value === 'reload') return '重新读取'
  return '放弃并离开'
})
</script>

<template>
  <div class="media-quality-settings">
    <header class="mq-toolbar">
      <div class="mq-status-bar">
        <span role="status" :class="{ conflict: conflict || (!settings && error), dirty: dirty && !conflict }">
          <IconCircleFilled :size="6" aria-hidden="true" />
          {{ conflict ? '版本冲突' : dirty ? '未保存草稿' : settings ? '已保存' : loading ? '正在读取' : '读取失败' }}
        </span>
        <span>已接入：缺集补全选优</span>
      </div>
      <div class="mq-actions">
        <button type="button" class="mq-button mq-quiet" :class="{ highlight: error || conflict }" :disabled="locked" @click="requestReload">重新读取</button>
        <button type="button" class="mq-button mq-quiet" :disabled="locked || !settings" @click="requestReset">恢复默认</button>
        <button type="button" class="mq-button" :disabled="locked || !settings" aria-haspopup="dialog" @click="previewOpen = true">
          <IconPlayerPlay :size="15" aria-hidden="true" />试算预览
        </button>
        <button type="button" class="mq-button mq-primary" :disabled="locked || !settings || !dirty || !isDraftValid || conflict" @click="save">
          {{ saving ? '保存中…' : '保存配置' }}
        </button>
      </div>
    </header>
    <p v-if="loading" class="mq-message" role="status">正在读取版本评分配置…</p>
    <p v-if="error" class="mq-message conflict" role="alert">
      <IconAlertTriangle :size="16" aria-hidden="true" />{{ error }}
      <button v-if="conflict || !settings" type="button" :disabled="locked" @click="requestReload">{{ conflict ? '重新读取最新配置' : '重试读取' }}</button>
    </p>
    <p v-if="settings && !isDraftValid" class="mq-message conflict" role="alert">
      <IconAlertTriangle :size="16" aria-hidden="true" />草稿有 {{ validationIssues.length }} 处错误，{{ validationIssues[0]?.message }}
    </p>
    <p v-if="notice" class="sr-only" role="status">{{ notice }}</p>

    <template v-if="settings">
      <section class="mq-section" aria-label="版本评分标准">
        <div class="mq-intro">
          <h2>版本评分标准</h2>
          <p>调整各画质维度权重，决定缺集补全与后续洗版如何评选更优版本。</p>
          <p class="mq-formula">展开分 = 权重 × 档位分；<span class="whitespace-nowrap">权重为 0 时不计分。</span></p>
          <p class="mq-focus">{{ focusSummary }}</p>
        </div>
        <MediaQualityPolicyEditor
          v-model="draft" :catalog="catalog" :defaults="settings.defaults" :generation="draftGeneration"
          :disabled="locked" :issues="validationIssues"
        />
      </section>
      <section class="mq-section" aria-label="洗版与多版本保留">
        <div class="mq-intro">
          <h2>洗版与多版本保留</h2>
          <p>控制同一部电影或同一集最终保留几份，以及触发替换时的防降级底线。</p>
        </div>
        <MediaQualityRetentionEditor
          v-model="retention" :catalog="catalog" :disabled="locked" :issues="validationIssues"
          :show-ranges="!!settings.policy.retention?.allowedRanges?.length || !!retention.allowedRanges?.length"
        />
      </section>
      <P115SidePanel v-if="previewOpen" wide title="版本对比与保留预览"
        :description="(dirty ? '按未保存草稿评估' : '按已保存配置评估') + '，仅预览，不会移动、替换或删除文件。'"
        @close="previewOpen = false">
        <MediaQualityPreviewPanel
          :token="token"
          v-model:candidates-text="candidatesText"
          v-model:comparison-kind="comparisonKind"
          :share-candidates="shareCandidates"
          :work-draft="workDraft"
          :parsed-candidates="parsedCandidates"
          :preview-input-error="previewInputError"
          :can-run-preview="canRunPreview"
          :previewing="previewing"
          :preview-error="previewError"
          :preview-result="previewResult"
          :preview-used-draft="previewUsedDraft"
          :preview-stale="previewStale"
          :policy="draft"
          :catalog="catalog"
          :disabled="locked"
          @add-share-candidate="addShareCandidate"
          @remove-share-candidate="removeShareCandidate"
          @run="runPreview"
          @fill-sample="fillSampleCandidates"
          @clear-inputs="clearPreviewInputs"
          @clear-work="clearWorkFilter"
        />
      </P115SidePanel>
    </template>
  </div>

  <P115ActionDialog v-if="dialog" :title="dialogTitle" @close="decide(false)">
    <p>{{ dialogBody }}</p>
    <template #footer>
      <button type="button" class="mq-button" @click="decide(false)">
        {{ dialog === 'leave' ? '继续编辑' : '取消' }}
      </button>
      <button type="button" class="mq-button mq-primary" @click="decide(true)">
        {{ dialogConfirmLabel }}
      </button>
    </template>
  </P115ActionDialog>
</template>

<style scoped>
.media-quality-settings {
  --mq-line: rgb(var(--line-default) / .65);
  --mq-muted: rgb(var(--content-secondary));
  --mq-soft: rgb(var(--color-slate-50));
  --mq-inset: 20px;
  container: quality / inline-size;
  width: 100%;
  min-width: 0;
  color: rgb(var(--content-primary));
  font-size: 14px;
}
.dark .media-quality-settings { --mq-soft: rgb(var(--color-slate-800) / .4); }
.mq-toolbar, .mq-status-bar, .mq-status-bar > span, .mq-actions, .mq-button, .mq-message {
  display: flex;
  align-items: center;
  gap: 8px;
}
.mq-toolbar {
  position: sticky;
  top: var(--workbench-header-height);
  z-index: 15;
  justify-content: space-between;
  flex-wrap: wrap;
  padding: 10px 0;
  background: rgb(var(--color-slate-50) / .95);
  backdrop-filter: blur(12px);
}
.dark .mq-toolbar { background: rgb(var(--color-slate-950) / .95); }
.mq-status-bar { color: var(--mq-muted); font-size: 13px; gap: 12px; }
.mq-status-bar > span + span { padding-left: 12px; border-left: 1px solid rgb(var(--line-default)); }
.dirty { color: rgb(var(--status-warning)); }
.conflict { color: rgb(var(--status-danger)); }
.mq-actions { margin-left: auto; }
.mq-button {
  display: inline-flex;
  justify-content: center;
  min-height: 36px;
  padding: 6px 14px;
  font-size: 14px;
  font-weight: 500;
  color: rgb(var(--content-primary));
  white-space: nowrap;
  border-radius: 8px;
  background: rgb(var(--surface-card));
  border: 1px solid rgb(var(--line-default));
  box-shadow: 0 1px 2px rgb(15 23 42 / .05);
}
.mq-button:focus-visible, .mq-section :deep(button:focus-visible) { outline: 2px solid rgb(var(--focus)); outline-offset: 1px; }
.mq-quiet { color: rgb(var(--content-secondary)); background: transparent; border-color: transparent; box-shadow: none; padding-inline: 8px; }
.mq-quiet.highlight, .mq-message button { color: rgb(var(--action-link)); font-weight: 600; }
.mq-button:hover:not(:disabled) { background: rgb(var(--surface-hover)); }
.mq-primary { background: rgb(var(--action-primary)); color: rgb(var(--action-on-primary)); border-color: transparent; }
.mq-primary:hover:not(:disabled) { background: rgb(var(--action-primary-hover)); }
.mq-button:disabled { opacity: .52; cursor: not-allowed; }
.mq-message { flex-wrap: wrap; margin-block: 8px; font-size: 13px; overflow-wrap: anywhere; }
.mq-section { display: grid; grid-template-columns: minmax(240px, 300px) minmax(0, 1fr); gap: 36px; align-items: start; padding-block: 22px 30px; }
.mq-section :deep(:is(button, input)) { scroll-margin-top: calc(var(--workbench-header-height) + 68px); }
.mq-section + .mq-section { border-top: 1px solid rgb(var(--line-default)); padding-top: 30px; }
.mq-intro { color: var(--mq-muted); font-size: 13px; line-height: 1.75; text-wrap: pretty; }
.mq-intro h2 { margin: 2px 0 6px; color: rgb(var(--content-primary)); font-size: 16px; font-weight: 600; }
.mq-formula, .mq-focus { margin-top: 10px; font-size: 12px; color: rgb(var(--color-slate-500)); }
.dark .mq-formula, .dark .mq-focus { color: rgb(var(--color-slate-400)); }
.mq-focus { margin-top: 4px; }
.mq-panel {
  min-width: 0;
  container: editor / inline-size;
  border: 1px solid rgb(var(--line-default));
  border-radius: 12px;
  box-shadow: 0 1px 3px rgb(15 23 42 / .05);
  background: #fff;
}
.dark .mq-panel { background: rgb(var(--color-slate-900)); }
.mq-panel :deep(.mq-head) { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; padding: 10px var(--mq-inset); font-weight: 500; }
.mq-panel :deep(.mq-expand) { display: grid; grid-template-rows: 1fr; }
.mq-panel :deep(.mq-expand > div) { min-height: 0; overflow: hidden; }
@media (prefers-reduced-motion: no-preference) {
  .mq-panel :deep(.mq-slide-enter-active), .mq-panel :deep(.mq-slide-leave-active) { transition: grid-template-rows .2s ease, opacity .18s ease; }
  .mq-panel :deep(.mq-slide-enter-from), .mq-panel :deep(.mq-slide-leave-to) { grid-template-rows: 0fr; opacity: 0; }
}
@container quality (max-width: 879px) {
  .mq-section { grid-template-columns: minmax(0,1fr); gap: 14px; }
}
@media (max-width: 959px) {
  .mq-section { grid-template-columns: minmax(0,1fr); gap: 14px; }
}
@media (max-width: 639px) {
  .media-quality-settings { --mq-inset: 14px; }
  .mq-toolbar { top: calc(var(--management-content-top) + 47px); padding: 6px 0 9px; }
  .mq-section :deep(:is(button, input)) { scroll-margin-block: calc(var(--management-content-top) + 140px) 96px; }
  .mq-status-bar { font-size: 12px; }
  .mq-actions { width: 100%; display: grid; grid-template-columns: auto auto 1fr 1fr; gap: 4px; }
  .mq-button { min-height: 42px; padding-inline: 6px; font-size: 13px; gap: 4px; }
  .mq-quiet { padding-inline: 3px; }
  .mq-section, .mq-section + .mq-section { padding-block: 14px 22px; }
  .mq-formula { margin-top: 5px; }
}
@media (max-width: 359px) {
  .mq-actions { grid-template-columns: 1fr 1fr; }
}
</style>
