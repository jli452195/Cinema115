<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { IconCopy, IconDownload, IconExternalLink, IconFile, IconLoader2, IconShare, IconX } from '@tabler/icons-vue'
import type ED2KFileList from './ED2KFileList.vue'
import type { TelegramED2KShareController } from '../composables/useTelegramED2KShare'

const props = defineProps<{ ed2kBatch?: InstanceType<typeof ED2KFileList>['batchBar']; ed2kShare: TelegramED2KShareController }>()
const emit = defineEmits<{ close: [] }>()
const ed2kFooterStatus = computed(() => props.ed2kShare.footerStatus.value)
</script>

<template>
  <div v-if="ed2kBatch?.pendingEpisodeFill" role="status" class="tg-share-status-bar is-warning">
    <span class="tg-share-status-text">补缺提交结果待核对（{{ ed2kBatch.pendingEpisodeFillDelivery }}，共 {{ ed2kBatch.pendingEpisodeFillCount }} 集）</span>
    <div class="tg-share-status-actions">
      <button type="button" class="tg-share-status-button" :disabled="ed2kBatch.busy" @click="ed2kBatch.retryEpisodeFill()">
        <IconLoader2 v-if="ed2kBatch.episodeFillApplying" :size="14" class="tg-spin" aria-hidden="true" />
        <span>{{ ed2kBatch.episodeFillApplying ? '核实中…' : '核实原提交' }}</span>
      </button>
      <RouterLink :to="ed2kBatch.pendingEpisodeFillRoute" class="tg-share-status-link" @click="emit('close')">
        <span>{{ ed2kBatch.pendingEpisodeFillLinkLabel }}</span>
        <IconExternalLink :size="12" aria-hidden="true" />
      </RouterLink>
    </div>
  </div>
  <div v-else-if="ed2kFooterStatus" role="status" class="tg-share-status-bar" :class="`is-${ed2kFooterStatus.tone}`">
    <span class="tg-share-status-text">{{ ed2kFooterStatus.message }}</span>
    <div class="tg-share-status-actions">
      <button v-if="ed2kFooterStatus.canRetryBatch" type="button" class="tg-share-status-button" :disabled="ed2kBatch?.busy || ed2kShare.submitting.value" @click="ed2kShare.retryPendingBatch()">
        <IconLoader2 v-if="ed2kShare.submittingBatch.value" :size="14" class="tg-spin" aria-hidden="true" />
        <span>{{ ed2kShare.submittingBatch.value ? '核实中…' : '核实原批次' }}</span>
      </button>
      <RouterLink to="/115/ed2k-share" class="tg-share-status-link" @click="emit('close')">
        <span>{{ ed2kFooterStatus.taskLinkLabel }}</span>
        <IconExternalLink :size="12" aria-hidden="true" />
      </RouterLink>
      <button v-if="ed2kFooterStatus.dismissible" type="button" class="tg-share-status-dismiss" aria-label="收起分享状态提示" @click="ed2kShare.dismissFooterStatus()">
        <IconX :size="14" aria-hidden="true" />
      </button>
    </div>
  </div>
  <div v-if="ed2kBatch?.visible" class="tg-batch-footer" role="group" :aria-label="ed2kBatch.episodeFillMode ? '补缺集批量操作' : 'ED2K 批量操作'">
    <div class="tg-batch-summary">
      <div class="tg-batch-heading">
        <strong aria-live="polite">{{ ed2kBatch.episodeFillMode ? `补缺已选 ${ed2kBatch.chosenCount} 集` : `已选 ${ed2kBatch.chosenCount} 项` }}</strong>
        <span v-if="ed2kBatch.hiddenCount" class="tg-batch-hidden">（{{ ed2kBatch.hiddenCount }} 项在其他筛选中）</span>
        <button v-if="ed2kBatch.chosenCount" type="button" class="tg-batch-clear" :disabled="ed2kBatch.busy" @click="ed2kBatch.clear()">清空选择</button>
      </div>
      <p v-if="ed2kBatch.cloudTargetName || ed2kBatch.shareTargetName || ed2kBatch.strmTargetName" class="tg-batch-targets">
        <span v-if="ed2kBatch.cloudTargetName">云下载：{{ ed2kBatch.cloudTargetName }}</span>
        <span v-if="ed2kBatch.shareTargetName">分享 STRM：{{ ed2kBatch.shareTargetName }}</span>
        <span v-if="ed2kBatch.strmTargetName">ED2K STRM：{{ ed2kBatch.strmTargetName }}</span>
      </p>
    </div>
    <div class="tg-batch-actions" :class="{ 'is-running': ed2kBatch.cloudBatchRunning }">
      <button v-if="ed2kBatch.cloudBatchRunning" type="button" class="tg-batch-pill" @click="ed2kBatch.stop()">停止后续提交</button>
      <template v-else>
        <button type="button" class="tg-batch-pill tg-batch-copy" aria-label="复制所选 ED2K 链接" :disabled="!ed2kBatch.chosenCount" @click="ed2kBatch.copySelected()"><IconCopy :size="14" aria-hidden="true" /><span>复制</span></button>
        <button type="button" class="tg-batch-pill" aria-label="云下载所选文件" :aria-busy="ed2kBatch.cloudSubmitting" :disabled="!ed2kBatch.canCloud" @click="ed2kBatch.downloadSelected()"><component :is="ed2kBatch.cloudSubmitting ? IconLoader2 : IconDownload" :size="14" :class="{ 'tg-spin': ed2kBatch.cloudSubmitting }" aria-hidden="true" /><span>{{ ed2kBatch.cloudSubmitting ? '提交中' : '云下载' }}</span></button>
        <button type="button" class="tg-batch-pill" aria-label="将所选文件转为 115 分享并生成分享 STRM" title="离线并创建 1 条平铺 115 分享，再写入默认分享 STRM 目录" :aria-busy="ed2kBatch.shareSubmitting" :disabled="!ed2kBatch.canShare" @click="ed2kBatch.shareSelected()"><component :is="ed2kBatch.shareSubmitting ? IconLoader2 : IconShare" :size="14" :class="{ 'tg-spin': ed2kBatch.shareSubmitting }" aria-hidden="true" /><span>{{ ed2kBatch.shareSubmitting ? '提交中' : '分享 STRM' }}</span></button>
        <button type="button" class="tg-batch-pill tg-batch-primary" aria-label="为所选文件生成 ED2K STRM" title="按 ED2K hash 与大小直接生成 STRM，写入所选 ED2K STRM 目录" :aria-busy="ed2kBatch.strmSubmitting" :disabled="!ed2kBatch.canStrm" @click="ed2kBatch.generateSelected()"><component :is="ed2kBatch.strmSubmitting ? IconLoader2 : IconFile" :size="14" :class="{ 'tg-spin': ed2kBatch.strmSubmitting }" aria-hidden="true" /><span>{{ ed2kBatch.strmSubmitting ? '提交中' : 'ED2K STRM' }}</span></button>
      </template>
    </div>
  </div>
</template>

<style scoped src="../styles/telegramBatchFooter.css"></style>
