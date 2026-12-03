<script setup lang="ts">
import { IconFolder } from '@tabler/icons-vue'
import { computed, ref } from 'vue'
import STRMDirectoryDialog from '../STRMDirectoryDialog.vue'
import type { ED2KSharePendingSubmission } from '../../types/ed2kShare'
import { strmDirectoryPath } from '../../utils/strmDirectory'

const props = defineProps<{
  token: string
  linksText: string
  outputDir: string
  defaultOutputDir: string
  parsedCount: number
  maxLinks: number
  exceedsMaxLinks: boolean
  ready: boolean
  submitting: boolean
  pendingSubmission: ED2KSharePendingSubmission | null
  draftMatchesPending: boolean
}>()

const emit = defineEmits<{
  (e: 'update:linksText', value: string): void
  (e: 'update:outputDir', value: string): void
  (e: 'submit'): void
  (e: 'retry-pending'): void
  (e: 'discard-pending'): void
}>()

const directoryOpen = ref(false)
const directoryLabel = computed(() => {
  if (props.outputDir) return strmDirectoryPath(props.outputDir)
  return props.defaultOutputDir ? `默认 · ${strmDirectoryPath(props.defaultOutputDir)}` : '沿用默认目录'
})

function onLinksInput(event: Event) {
  emit('update:linksText', (event.target as HTMLTextAreaElement).value)
}

function selectOutputDirectory(path: string) {
  emit('update:outputDir', path)
  directoryOpen.value = false
}

function clearDraft() {
  emit('update:linksText', '')
}
</script>

<template>
  <section
    class="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-700 dark:bg-slate-900 sm:p-5"
    aria-label="提交 ED2K 批次"
  >
    <div class="mb-3 flex flex-wrap items-start justify-between gap-2">
      <div class="min-w-0">
        <h2 class="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
          <!-- Tabler: link -->
          <svg
            class="h-4 w-4 shrink-0 text-blue-600 dark:text-blue-400"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M9 15l6 -6" />
            <path d="M11 6l.463 -.536a5 5 0 0 1 7.071 7.072l-.534 .464" />
            <path d="M13 18l-.397 .534a5.068 5.068 0 0 1 -7.127 0a4.972 4.972 0 0 1 0 -7.071l.524 -.463" />
          </svg>
          <span>新建 ED2K 转 115 分享批次</span>
        </h2>
        <p class="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
          整次提交仅创建一个 115 分享，每个有效文件各生成独立 <code>.strm</code>。
        </p>
      </div>

      <span
        class="inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-medium"
        :class="
          exceedsMaxLinks
            ? 'bg-red-50 text-red-700 ring-1 ring-inset ring-red-200 dark:bg-red-950/50 dark:text-red-300 dark:ring-red-800'
            : 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'
        "
      >
        已识别 {{ parsedCount }} 条<template v-if="maxLinks > 0"> / 上限 {{ maxLinks }} 条</template>
      </span>
    </div>

    <!-- 结果未知时的幂等确认条：原样保留 requestId 与 payload，避免重复新建批次 -->
    <div
      v-if="pendingSubmission"
      role="region"
      aria-label="待确认的提交结果"
      class="mb-4 rounded-xl border border-amber-200 bg-amber-50/90 p-3 text-xs text-amber-900 dark:border-amber-800/80 dark:bg-amber-950/40 dark:text-amber-200"
    >
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0 flex-1 space-y-1">
          <div class="flex items-center gap-1.5 font-medium">
            <!-- Tabler: alert-triangle -->
            <svg
              class="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M12 9v4" />
              <path d="M10.363 3.591l-8.106 13.534a1.914 1.914 0 0 0 1.636 2.871h16.214a1.914 1.914 0 0 0 1.636 -2.87l-8.106 -13.536a1.914 1.914 0 0 0 -3.274 0z" />
              <path d="M12 16h.01" />
            </svg>
            <span>上次提交结果未知（{{ pendingSubmission.links.length }} 条链接）</span>
          </div>
          <p class="text-amber-800/90 dark:text-amber-200/90">
            {{ pendingSubmission.errorMessage }}。点击「重试确认原批次」将复用同一请求编号与原始提交内容，若后端已受理会直接返回原任务，不会重复创建。
          </p>
          <p class="text-[11px] text-amber-700/90 dark:text-amber-300/80">
            原输出目录：{{ pendingSubmission.outputDir ? strmDirectoryPath(pendingSubmission.outputDir) : '沿用默认设置' }}
            <span v-if="!draftMatchesPending" class="ml-2 font-medium">
              · 当前草稿已修改，重试仍按原提交内容确认
            </span>
          </p>
        </div>

        <div class="flex shrink-0 flex-wrap items-center gap-2">
          <button
            type="button"
            class="inline-flex items-center gap-1.5 rounded-lg bg-amber-600 px-3 py-1.5 text-xs font-medium text-white transition hover:bg-amber-700 disabled:cursor-not-allowed disabled:opacity-60 dark:bg-amber-500 dark:text-slate-950 dark:hover:bg-amber-400"
            :disabled="submitting"
            @click="emit('retry-pending')"
          >
            <!-- Tabler: refresh -->
            <svg
              class="h-3.5 w-3.5"
              :class="{ 'animate-spin': submitting }"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.8"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4" />
              <path d="M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4" />
            </svg>
            <span>{{ submitting ? '确认中…' : '重试确认原批次' }}</span>
          </button>
          <button
            type="button"
            class="rounded-lg border border-amber-300 bg-white/80 px-2.5 py-1.5 text-xs font-medium text-amber-900 transition hover:bg-white disabled:cursor-not-allowed disabled:opacity-60 dark:border-amber-700 dark:bg-slate-900/60 dark:text-amber-200 dark:hover:bg-slate-900"
            :disabled="submitting"
            @click="emit('discard-pending')"
          >
            放弃待确认
          </button>
        </div>
      </div>
    </div>

    <form class="space-y-3" @submit.prevent="emit('submit')">
      <div>
        <div class="mb-1.5 flex items-center justify-between gap-2">
          <label
            for="ed2k-share-links"
            class="text-xs font-medium text-slate-700 dark:text-slate-300"
          >
            ED2K 链接（支持粘贴单条或多条，自动去重提取完整链接）
          </label>
          <button
            v-if="linksText"
            type="button"
            class="text-xs text-slate-500 transition hover:text-slate-700 dark:text-slate-400 dark:hover:text-slate-200"
            :disabled="submitting"
            @click="clearDraft"
          >
            清空草稿
          </button>
        </div>
        <textarea
          id="ed2k-share-links"
          :value="linksText"
          rows="5"
          spellcheck="false"
          placeholder="粘贴一条或多条完整 ed2k://|file|...|/ 链接，支持混合文本或每行一条"
          class="block w-full resize-y rounded-xl border border-slate-200 bg-slate-50/70 px-3 py-2 font-mono text-xs leading-5 text-slate-900 placeholder:text-slate-400 focus:border-blue-500 focus:bg-white focus:outline-none focus:ring-2 focus:ring-blue-500/20 disabled:cursor-not-allowed disabled:opacity-60 dark:border-slate-700 dark:bg-slate-950/60 dark:text-slate-100 dark:placeholder:text-slate-500 dark:focus:border-blue-400 dark:focus:bg-slate-950"
          :disabled="submitting"
          @input="onLinksInput"
        />
        <p
          v-if="exceedsMaxLinks"
          role="alert"
          class="mt-1.5 flex items-center gap-1.5 text-xs text-red-600 dark:text-red-400"
        >
          <!-- Tabler: alert-circle -->
          <svg
            class="h-3.5 w-3.5 shrink-0"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M3 12a9 9 0 1 0 18 0a9 9 0 0 0 -18 0" />
            <path d="M12 8v4" />
            <path d="M12 16h.01" />
          </svg>
          <span>
            当前共识别 {{ parsedCount }} 条，超出单次上限 {{ maxLinks }} 条；整批不会自动截断，请精简后再提交。
          </span>
        </p>
      </div>

      <div class="grid gap-x-3 gap-y-1 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-end">
        <div class="min-w-0">
          <span
            id="ed2k-share-output-label"
            class="mb-1 block text-xs font-medium text-slate-700 dark:text-slate-300"
          >
            本次 STRM 输出目录
          </span>
          <div class="flex min-w-0 items-center gap-2">
            <button
              type="button"
              aria-haspopup="dialog"
              aria-labelledby="ed2k-share-output-label ed2k-share-output-action ed2k-share-output-path"
              aria-describedby="ed2k-share-output-hint"
              :title="directoryLabel"
              :disabled="submitting"
              class="flex h-9 min-w-0 flex-1 items-center gap-2 rounded-xl border border-slate-200 bg-slate-50/70 px-3 text-left text-xs text-slate-700 hover:border-blue-400 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-60 dark:border-slate-700 dark:bg-slate-950/60 dark:text-slate-200"
              @click="directoryOpen = true"
            >
              <IconFolder :size="16" class="shrink-0" aria-hidden="true" />
              <span id="ed2k-share-output-path" class="min-w-0 flex-1 truncate">{{ directoryLabel }}</span>
              <span id="ed2k-share-output-action" class="shrink-0 text-blue-600 dark:text-blue-400">选择目录</span>
            </button>
            <button
              v-if="outputDir"
              type="button"
              :disabled="submitting"
              class="shrink-0 rounded-lg px-2 py-2 text-xs text-slate-600 hover:bg-slate-100 disabled:opacity-60 dark:text-slate-300 dark:hover:bg-slate-800"
              @click="emit('update:outputDir', '')"
            >
              恢复默认
            </button>
          </div>
        </div>

        <p id="ed2k-share-output-hint" class="text-[11px] text-slate-500 dark:text-slate-400 sm:col-start-1 sm:row-start-2">
          选择仅用于本次批次。
        </p>

        <button
          type="submit"
          class="mt-2 inline-flex h-9 shrink-0 items-center justify-center gap-1.5 rounded-xl bg-blue-600 px-4 text-xs font-medium text-white shadow-sm transition hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-blue-500 dark:hover:bg-blue-400 sm:col-start-2 sm:row-start-1 sm:mt-0"
          :disabled="!ready || submitting || !!pendingSubmission || parsedCount === 0 || exceedsMaxLinks"
        >
          <!-- Tabler: loader-2 / send -->
          <svg
            v-if="submitting"
            class="h-4 w-4 animate-spin"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M12 3a9 9 0 1 0 9 9" />
          </svg>
          <svg
            v-else
            class="h-4 w-4"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M10 14l11 -11" />
            <path d="M21 3l-6.5 18a.55 .55 0 0 1 -1 0l-3.5 -7l-7 -3.5a.55 .55 0 0 1 0 -1l18 -6.5" />
          </svg>
          <span>{{ submitting ? '提交中…' : '创建分享并生成 STRM' }}</span>
        </button>
      </div>
    </form>
    <STRMDirectoryDialog
      v-if="directoryOpen"
      :token="token"
      title="选择本次 STRM 输出目录"
      @close="directoryOpen = false"
      @select="selectOutputDirectory"
    />
  </section>
</template>
