<script setup lang="ts">
import { computed } from 'vue'
import { IconAlertTriangle, IconCheck, IconDeviceFloppy, IconRefresh, IconRestore } from '@tabler/icons-vue'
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
        <span class="mq-status-label">共享评分配置</span>
        <span v-if="conflict" class="mq-pill mq-pill-conflict">版本冲突</span>
        <span v-else-if="dirty" class="mq-pill mq-pill-dirty">未保存草稿</span>
        <span v-else-if="settings" class="mq-pill mq-pill-synced">已保存</span>
      </div>

      <div class="mq-actions">
        <button type="button" class="mq-button mq-quiet" :disabled="locked" @click="requestReload">
          <IconRefresh :size="15" aria-hidden="true" />
          重新读取
        </button>
        <button type="button" class="mq-button" :disabled="locked || !settings" @click="requestReset">
          <IconRestore :size="15" aria-hidden="true" />
          恢复默认
        </button>
        <button
          type="button"
          class="mq-button mq-primary"
          :disabled="locked || !settings || !dirty || !isDraftValid"
          @click="save"
        >
          <IconDeviceFloppy :size="15" aria-hidden="true" />
          {{ saving ? '保存中…' : '保存配置' }}
        </button>
      </div>
    </header>

    <p v-if="loading" class="mq-loading" role="status">正在读取版本评分配置…</p>

    <div v-if="error" class="mq-banner mq-banner-error" role="alert">
      <IconAlertTriangle :size="17" aria-hidden="true" />
      <div class="mq-banner-content">
        <p>{{ error }}</p>
        <div v-if="conflict || !settings" class="mq-banner-actions">
          <button type="button" class="mq-button" :disabled="locked" @click="requestReload">
            <IconRefresh :size="14" aria-hidden="true" />
            {{ conflict ? '重新读取最新配置' : '重试读取' }}
          </button>
        </div>
      </div>
    </div>

    <div v-if="settings && !isDraftValid" class="mq-banner mq-banner-warning" role="alert">
      <IconAlertTriangle :size="17" aria-hidden="true" />
      <div class="mq-banner-content">
        <p>当前草稿有 {{ validationIssues.length }} 处参数超出允许范围：{{ validationIssues[0]?.message }}</p>
      </div>
    </div>

    <div v-if="settings" class="mq-workspace">
      <MediaQualityPolicyEditor
        v-model="draft"
        :catalog="catalog"
        :generation="draftGeneration"
        :disabled="locked"
        :issues="validationIssues"
      />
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
        :dirty="dirty"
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
    </div>

    <p v-if="notice" class="mq-notice" role="status">
      <IconCheck :size="16" aria-hidden="true" />
      <span>{{ notice }}</span>
    </p>

    <p class="mq-scope">
      本页仅维护共享版本评分配置与分槽预览排名，任何设置与评估都不会移动、替换或删除媒体文件；资源检索排序与自动更换将在后续阶段接入。
    </p>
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
  display: grid;
  gap: 16px;
  min-width: 0;
  color: rgb(var(--color-slate-800));
}

.mq-toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px 14px;
  min-height: 40px;
}

.mq-status-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}

.mq-status-label {
  font-size: 13px;
  font-weight: 600;
  color: rgb(var(--color-slate-700));
}

.mq-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 500;
  white-space: nowrap;
}
.mq-pill-dirty { background: rgb(245 158 11 / .14); color: #a16207; }
.mq-pill-conflict { background: rgb(220 38 38 / .12); color: #b91c1c; }
.mq-pill-synced { background: rgb(var(--color-slate-200) / .6); color: rgb(var(--color-slate-600)); }

.mq-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.mq-button {
  display: inline-flex;
  justify-content: center;
  align-items: center;
  gap: 6px;
  min-height: 36px;
  padding: 7px 12px;
  border: 1px solid rgb(var(--color-slate-200) / .9);
  border-radius: 8px;
  background: rgb(var(--color-slate-50) / .7);
  color: rgb(var(--color-slate-700));
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}
.mq-quiet { border-color: transparent; background: transparent; }
.mq-primary { border-color: #2563eb; background: #2563eb; color: #fff; }
.mq-button:disabled { opacity: .45; cursor: default; }
.mq-button:focus-visible { outline: 2px solid rgb(var(--focus)); outline-offset: 2px; }

.mq-loading { font-size: 12px; color: rgb(var(--color-slate-500)); line-height: 1.8; }

.mq-banner {
  display: flex;
  align-items: flex-start;
  gap: 9px;
  padding: 11px 13px;
  border: 1px solid;
  border-radius: 10px;
  font-size: 12px;
  line-height: 1.75;
  overflow-wrap: anywhere;
}
.mq-banner > svg { flex-shrink: 0; margin-top: 2px; }
.mq-banner-content { display: grid; gap: 8px; min-width: 0; }
.mq-banner-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.mq-banner-error { color: #b91c1c; background: rgb(220 38 38 / .04); border-color: rgb(220 38 38 / .2); }
.mq-banner-warning { color: #92400e; background: rgb(245 158 11 / .06); border-color: rgb(245 158 11 / .25); }

.mq-workspace {
  display: grid;
  grid-template-columns: minmax(0, 1.08fr) minmax(0, .92fr);
  gap: 16px;
  align-items: start;
}

.mq-notice {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: rgb(var(--color-slate-600));
}

.mq-scope {
  font-size: 11px;
  line-height: 1.8;
  color: rgb(var(--color-slate-500));
}

.dark .media-quality-settings { color: rgb(var(--color-slate-200)); }
.dark .mq-status-label { color: rgb(var(--color-slate-200)); }
.dark .mq-pill-dirty { background: rgb(245 158 11 / .18); color: #fcd34d; }
.dark .mq-pill-conflict { background: rgb(220 38 38 / .18); color: #fca5a5; }
.dark .mq-pill-synced { background: rgb(var(--color-slate-800)); color: rgb(var(--color-slate-300)); }
.dark .mq-button { border-color: rgb(var(--color-slate-700)); background: rgb(var(--color-slate-800) / .65); color: rgb(var(--color-slate-200)); }
.dark .mq-quiet { border-color: transparent; background: transparent; }
.dark .mq-primary { border-color: #2563eb; background: #2563eb; color: #fff; }
.dark .mq-banner-error { color: #fca5a5; background: rgb(220 38 38 / .1); border-color: rgb(220 38 38 / .28); }
.dark .mq-banner-warning { color: #fcd34d; background: rgb(245 158 11 / .1); border-color: rgb(245 158 11 / .28); }
.dark .mq-loading, .dark .mq-notice, .dark .mq-scope { color: rgb(var(--color-slate-400)); }

@media (hover: hover) {
  .mq-button:not(:disabled):hover { filter: brightness(.96); }
  .mq-quiet:not(:disabled):hover { background: rgb(var(--color-slate-200) / .45); }
  .dark .mq-quiet:not(:disabled):hover { background: rgb(var(--color-slate-800) / .75); }
}

@media (max-width: 1023px) {
  .mq-workspace { grid-template-columns: minmax(0, 1fr); }
}

@media (max-width: 639px) {
  .mq-actions { width: 100%; justify-content: flex-end; }
  .mq-button { min-height: 42px; padding-inline: 10px; }
  .mq-actions .mq-primary { flex: 1 1 auto; }
}
</style>
