<script setup lang="ts">
import { computed } from 'vue'
import { IconAlertCircle, IconCheck, IconExternalLink, IconFolder, IconLoader2, IconRefresh, IconShare } from '@tabler/icons-vue'
import FloatingDialog from './FloatingDialog.vue'
import type { TelegramED2KShareController } from '../composables/useTelegramED2KShare'

const props = defineProps<{
  share: TelegramED2KShareController
}>()
const emit = defineEmits<{ close: []; navigate: [] }>()

const snapshot = computed(() => props.share.batchSnapshot.value)
const result = computed(() => props.share.batchResult.value)
const pending = computed(() => props.share.batchPending.value)

const canConfirm = computed(() => {
  if (!snapshot.value || props.share.submitting.value || props.share.stateLoading.value || result.value) return false
  if (pending.value) return true
  if (props.share.stateError.value || !props.share.ready.value) return false
  return !props.share.batchExceedsMaxLinks.value
})

const confirmButtonLabel = computed(() => {
  if (props.share.submitting.value) return pending.value ? '核实中…' : '提交中…'
  if (pending.value) return '核实原批次'
  return '确认生成'
})

function handlePrimaryAction() {
  if (pending.value) {
    void props.share.retryPendingBatch()
    return
  }
  void props.share.submitBatch()
}
</script>

<template>
  <FloatingDialog
    title="确认分享 STRM"
    close-label="关闭 TG 频道搜索"
    size="config"
    mobile-presentation="sheet"
    :close-disabled="share.submitting.value"
    class="tg-share-confirm-page"
    @close="emit('close')"
  >
    <div v-if="snapshot" class="tsc-body">
      <section class="tsc-card tsc-summary" aria-label="分享批次摘要">
        <div class="tsc-metrics">
          <div class="tsc-metric">
            <span class="tsc-label">已选文件</span>
            <strong>{{ snapshot.links.length }} 条</strong>
          </div>
          <div v-if="snapshot.hiddenCount" class="tsc-metric is-warning">
            <span class="tsc-label">当前筛选隐藏</span>
            <strong>{{ snapshot.hiddenCount }} 条</strong>
          </div>
          <div class="tsc-metric">
            <span class="tsc-label">115 分享 STRM 输出目录</span>
            <strong class="tsc-path">{{ snapshot.outputDir || (share.stateLoading.value ? '读取中…' : '沿用默认输出目录') }}</strong>
          </div>
        </div>
        <ul class="tsc-notes">
          <li>本次将创建 <strong>1 条平铺 115 分享</strong>，再按「115 分享 STRM」默认输出目录生成 STRM，并自动回收临时工作目录。</li>
          <li v-if="snapshot.distinctCount <= 1">当前仅包含 1 个不同文件，无需整理下载暂存目录。</li>
          <li v-else>当前包含 {{ snapshot.distinctCount }} 个不同文件，多文件批次将使用已有整理下载暂存目录（具体配置由服务端提交时核验）。</li>
        </ul>
      </section>

      <div v-if="share.stateLoading.value && !share.stateLoaded.value" role="status" class="tsc-banner tsc-info">
        <IconLoader2 :size="16" class="tsc-spin" aria-hidden="true" />
        <span>正在读取 ED2K 转 115 分享配置…</span>
      </div>

      <div v-else-if="share.stateError.value" role="alert" class="tsc-banner tsc-error">
        <IconAlertCircle :size="16" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p>{{ share.stateError.value }}</p>
          <button type="button" class="tsc-inline-action" :disabled="share.stateLoading.value" @click="share.ensureState(true)">
            <IconRefresh :size="14" aria-hidden="true" />
            <span>重新读取配置</span>
          </button>
        </div>
      </div>

      <div v-else-if="share.stateLoaded.value && !share.ready.value && !result" role="alert" class="tsc-banner tsc-warning">
        <IconAlertCircle :size="16" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p>{{ share.setupMessage.value || '请先完成 ED2K 转 115 分享配置。' }}</p>
          <RouterLink to="/115/ed2k-share" class="tsc-inline-link" @click="emit('navigate')">
            <span>前往 ED2K 分享配置</span>
            <IconExternalLink :size="13" aria-hidden="true" />
          </RouterLink>
        </div>
      </div>

      <div v-if="share.batchExceedsMaxLinks.value && !pending && !result" role="alert" class="tsc-banner tsc-error">
        <IconAlertCircle :size="16" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p>本次已选 {{ snapshot.links.length }} 条，超过单批上限 {{ share.maxLinks.value }} 条；系统不会截断，请返回取消至少 {{ snapshot.links.length - share.maxLinks.value }} 条后再提交。</p>
        </div>
      </div>

      <div v-if="pending && !result" role="alert" class="tsc-banner tsc-warning">
        <IconAlertCircle :size="16" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p>
            {{ share.hasOtherBatchPending.value ? `存在上一批（共 ${pending.links.length} 条）结果尚未确认，已锁定原请求编号以防重复建批。` : '本次提交响应未知，已保留原请求编号与完整链接列表。请点击下方「核实原批次」确认是否已入队，避免重复创建分享。' }}
          </p>
          <RouterLink to="/115/ed2k-share" class="tsc-inline-link" @click="emit('navigate')">
            <span>前往分享任务页核对</span>
            <IconExternalLink :size="13" aria-hidden="true" />
          </RouterLink>
        </div>
      </div>

      <div v-else-if="share.batchError.value && !result" role="alert" class="tsc-banner tsc-error">
        <IconAlertCircle :size="16" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p>{{ share.batchError.value }}</p>
          <RouterLink v-if="share.batchNeedsConfig.value" to="/115/ed2k-share" class="tsc-inline-link" @click="emit('navigate')">
            <span>前往 ED2K 分享配置</span>
            <IconExternalLink :size="13" aria-hidden="true" />
          </RouterLink>
        </div>
      </div>

      <div v-if="result" role="status" class="tsc-banner tsc-success">
        <IconCheck :size="17" aria-hidden="true" />
        <div class="tsc-banner-content">
          <p><strong>已入队</strong>：{{ result.verifiedPending ? `已核实原批次（共 ${result.total} 条），未重复新建。` : `共 ${result.total} 条已加入后台队列，完成后将写入 ${result.outputDir || '默认分享 STRM 目录'}。` }}</p>
        </div>
      </div>

      <details class="tsc-card tsc-files" :open="snapshot.files.length <= 8">
        <summary>
          <IconFolder :size="15" aria-hidden="true" />
          <span>已冻结文件列表（{{ snapshot.files.length }} 条<template v-if="snapshot.hiddenCount">，含 {{ snapshot.hiddenCount }} 条隐藏</template>）</span>
        </summary>
        <ol class="tsc-file-list">
          <li v-for="file in snapshot.files" :key="file.id">
            <span class="tsc-file-name">{{ file.name }}</span>
            <span class="tsc-file-size">{{ file.sizeText }}</span>
          </li>
        </ol>
      </details>
    </div>

    <template #footer>
      <div class="tsc-footer">
        <button type="button" class="tsc-button tsc-secondary" :disabled="share.submitting.value" @click="emit('close')">
          {{ result ? '返回搜索结果' : '返回修改' }}
        </button>
        <RouterLink v-if="result" to="/115/ed2k-share" class="tsc-button tsc-primary" @click="emit('navigate')">
          <IconExternalLink :size="15" aria-hidden="true" />
          <span>查看分享任务</span>
        </RouterLink>
        <button v-else type="button" class="tsc-button tsc-primary" :disabled="!canConfirm" :aria-busy="share.submitting.value" @click="handlePrimaryAction">
          <component :is="share.submitting.value ? IconLoader2 : pending ? IconRefresh : IconShare" :size="15" :class="{ 'tsc-spin': share.submitting.value }" aria-hidden="true" />
          <span>{{ confirmButtonLabel }}</span>
        </button>
      </div>
    </template>
  </FloatingDialog>
</template>

<style scoped>
.tsc-body { display: grid; gap: 12px; color: var(--search-dialog-text); }
.tsc-card { padding: 12px 14px; border: 1px solid var(--search-dialog-card-border); border-radius: 12px; background: var(--search-dialog-card); }
.tsc-metrics { display: grid; grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); gap: 10px 16px; }
.tsc-metric { display: grid; gap: 2px; min-width: 0; }
.tsc-label { font-size: 11px; color: var(--search-dialog-muted); }
.tsc-metric strong { font-size: 13px; font-weight: 600; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.tsc-metric.is-warning strong { color: #b45309; }
.dark .tsc-metric.is-warning strong { color: #fcd34d; }
.tsc-notes { margin: 10px 0 0; padding: 10px 0 0 18px; border-top: 1px solid var(--search-dialog-card-border); display: grid; gap: 4px; font-size: 12px; line-height: 1.65; color: var(--search-dialog-muted); list-style: disc; }
.tsc-notes strong { color: var(--search-dialog-text); font-weight: 600; }
.tsc-banner { display: flex; align-items: flex-start; gap: 8px; padding: 10px 12px; border-radius: 10px; font-size: 12px; line-height: 1.65; overflow-wrap: anywhere; }
.tsc-banner > svg { flex: none; margin-top: 2px; }
.tsc-banner-content { display: grid; gap: 4px; min-width: 0; }
.tsc-banner-content p { margin: 0; }
.tsc-info { background: var(--search-dialog-card); color: var(--search-dialog-muted); }
.tsc-warning { background: rgb(217 119 6 / 12%); color: #92400e; }
.dark .tsc-warning { background: rgb(217 119 6 / 18%); color: #fcd34d; }
.tsc-error { background: rgb(239 68 68 / 10%); color: #b91c1c; }
.dark .tsc-error { background: rgb(239 68 68 / 16%); color: #fca5a5; }
.tsc-success { background: #e6f2e9; color: #246044; }
.dark .tsc-success { background: #223d31; color: #a5d8b8; }
.tsc-inline-link, .tsc-inline-action { display: inline-flex; align-items: center; gap: 4px; width: fit-content; min-height: 32px; color: inherit; font-weight: 600; text-decoration: underline; text-underline-offset: 3px; }
.tsc-files > summary { display: inline-flex; align-items: center; gap: 6px; cursor: pointer; font-size: 12px; font-weight: 600; color: var(--search-dialog-primary); }
.tsc-file-list { margin: 10px 0 0; padding: 10px 0 0 18px; border-top: 1px solid var(--search-dialog-card-border); display: grid; gap: 6px; font-size: 12px; line-height: 1.5; }
.tsc-file-list li { display: flex; align-items: baseline; justify-content: space-between; gap: 10px; }
.tsc-file-name { min-width: 0; overflow-wrap: anywhere; color: var(--search-dialog-text); }
.tsc-file-size { flex: none; font-size: 11px; color: var(--search-dialog-muted); font-variant-numeric: tabular-nums; white-space: nowrap; }
.tsc-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; }
.tsc-button { display: inline-flex; align-items: center; justify-content: center; gap: 6px; min-height: 38px; padding: 7px 16px; border: 0; border-radius: 999px; font-size: 12px; font-weight: 600; text-decoration: none; white-space: nowrap; cursor: pointer; transition: background-color .15s ease; }
.tsc-secondary { background: var(--search-dialog-secondary-background); color: var(--search-dialog-text); }
.tsc-primary { background: var(--search-dialog-action-background); box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--search-dialog-primary) 26%, transparent); color: var(--search-dialog-primary); }
.tsc-button:disabled { opacity: .45; cursor: default; }
.tsc-button:focus-visible, .tsc-inline-link:focus-visible, .tsc-inline-action:focus-visible, summary:focus-visible { outline: 2px solid var(--search-dialog-primary); outline-offset: 2px; }
.tsc-spin { animation: tsc-spin 1s linear infinite; }
@keyframes tsc-spin { to { transform: rotate(360deg); } }
@media (hover: hover) {
  .tsc-secondary:hover:not(:disabled) { background: var(--search-dialog-secondary-hover); }
  .tsc-primary:hover:not(:disabled) { background: var(--search-dialog-action-hover); }
}
@media (max-width: 639px) {
  .tsc-inline-link, .tsc-inline-action { min-height: 44px; }
  .tsc-footer { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.35fr); gap: 8px; }
  .tsc-button { min-height: 44px; padding: 8px 10px; font-size: 13px; white-space: normal; text-align: center; }
}
@media (prefers-reduced-motion: reduce) {
  .tsc-button { transition: none; }
  .tsc-spin { animation: none; }
}
</style>
