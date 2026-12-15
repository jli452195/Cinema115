<script setup lang="ts">
import { computed } from 'vue'
import {
  IconAlertTriangle,
  IconBell,
  IconBrandTelegram,
  IconEdit,
  IconKey,
  IconPlus,
  IconRefresh,
  IconShieldCheck,
  IconTrash,
  IconUsers,
} from '@tabler/icons-vue'
import SortableList from './SortableList.vue'
import TelegramAvatar from './TelegramAvatar.vue'
import TelegramModuleCard from './TelegramModuleCard.vue'
import type { TelegramBotConfig, TelegramBotModule } from '../types/telegramBots'

const props = defineProps<{
  token: string
  bot: TelegramBotConfig
  modules: TelegramBotModule[]
  busyModuleIds: Set<string>
  testing?: boolean
  disabled?: boolean
  dragging?: boolean
}>()

const emit = defineEmits<{
  edit: [bot: TelegramBotConfig]
  remove: [bot: TelegramBotConfig]
  test: [bot: TelegramBotConfig]
  unassignModule: [module: TelegramBotModule]
  start: [item: TelegramBotModule]
  end: []
  updateModules: [items: TelegramBotModule[]]
  move: [module: TelegramBotModule, direction: 'up' | 'down']
}>()

// Bot 连接与启用状态徽标
const status = computed(() => {
  if (!props.bot.configured) return { label: '未配置 Token', tone: 'warning' }
  if (!props.bot.enabled) return { label: '已停用', tone: 'neutral' }
  if (props.bot.lastError) return { label: '连接失败', tone: 'error' }
  if (props.bot.connected) return { label: '已连接', tone: 'success' }
  if (props.bot.running) return { label: '连接中', tone: 'info' }
  return { label: '已启用', tone: 'info' }
})

// 仅在已配置 Token 时通过后端代理加载真实头像，变更配置版本自动刷新缓存键
const avatarSrc = computed(() => {
  if (!props.bot.configured) return ''
  const version = `${props.bot.revision}-${props.bot.identity?.id || 0}`
  return `/api/admin/telegram/bots/${encodeURIComponent(props.bot.id)}/avatar?v=${encodeURIComponent(version)}`
})

const allowedChatCount = computed(() =>
  props.bot.allowedChatIDs
    .split(',')
    .map(item => item.trim())
    .filter(Boolean).length,
)
</script>

<template>
  <article
    class="telegram-bot-card min-w-0 overflow-hidden rounded-2xl border border-slate-200/90 bg-white dark:border-slate-800 dark:bg-slate-900"
    :class="{ 'is-drag-target': dragging }"
  >
    <div class="space-y-4 p-4 sm:p-5">
      <!-- 卡片头部：真实 Bot 头像（带在线圆点）、名称、用户名与状态胶囊 -->
      <header class="flex min-w-0 flex-wrap items-start gap-3">
        <div class="relative shrink-0">
          <TelegramAvatar
            :token="token"
            :src="avatarSrc"
            :size="44"
            class="bot-avatar bg-blue-600 text-white ring-2 ring-slate-200/80 dark:ring-slate-700/80"
          >
            <IconBrandTelegram :size="23" aria-hidden="true" />
          </TelegramAvatar>
          <span
            class="bot-avatar-dot absolute -bottom-0.5 -right-0.5 h-3 w-3 rounded-full ring-2 ring-white dark:ring-slate-900"
            :class="'dot-' + status.tone"
            aria-hidden="true"
          ></span>
        </div>
        <div class="min-w-0 flex-1">
          <h2 class="truncate text-base font-semibold text-slate-900 dark:text-slate-100" :title="bot.name">
            {{ bot.name }}
          </h2>
          <p
            class="mt-0.5 truncate text-xs"
            :class="
              bot.identity?.username
                ? 'font-mono text-blue-600 dark:text-blue-400'
                : 'text-slate-500 dark:text-slate-400'
            "
          >
            {{ bot.identity?.username ? '@' + bot.identity.username : '配置后验证 Bot 身份' }}
          </p>
        </div>
        <span
          class="bot-status inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium"
          :class="'status-' + status.tone"
        >
          <span class="h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true"></span>
          {{ status.label }}
        </span>
      </header>

      <!-- 未配置 Token 时保留明确引导条；已配置时展示紧凑的凭证与白名单元数据标签 -->
      <div
        v-if="!bot.configured"
        class="flex min-w-0 items-center gap-2 rounded-xl border border-amber-200/80 bg-amber-50/75 px-3 py-2 text-xs text-amber-800 dark:border-amber-900/70 dark:bg-amber-950/35 dark:text-amber-300"
      >
        <IconKey :size="14" class="shrink-0" aria-hidden="true" />
        <span class="min-w-0 flex-1 truncate">尚未填写 Bot Token</span>
        <button
          type="button"
          class="shrink-0 rounded-lg bg-white/80 px-2 py-1 text-xs font-medium text-blue-600 shadow-sm hover:bg-white disabled:opacity-40 dark:bg-slate-900/70 dark:text-blue-300 dark:hover:bg-slate-900"
          :disabled="disabled"
          @click="emit('edit', bot)"
        >
          填写 Token
        </button>
      </div>
      <div v-else class="flex flex-wrap items-center gap-1.5" aria-label="Bot 配置摘要">
        <span class="bot-meta-chip">
          <IconShieldCheck :size="13" class="text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          Token 已加密
        </span>
        <span class="bot-meta-chip" :class="{ 'is-warning': !allowedChatCount }">
          <IconUsers :size="13" aria-hidden="true" />
          {{ allowedChatCount ? `允许 ${allowedChatCount} 个聊天` : '未设私聊白名单' }}
        </span>
        <span v-if="bot.notificationChatID" class="bot-meta-chip">
          <IconBell :size="13" aria-hidden="true" />
          已配通知聊天
        </span>
        <span v-if="bot.identity?.webhookConfigured" class="bot-meta-chip is-warning">
          <IconAlertTriangle :size="13" aria-hidden="true" />
          已设 Webhook
        </span>
      </div>

      <!-- 最近错误提示 -->
      <p
        v-if="bot.lastError"
        class="line-clamp-2 break-words rounded-xl bg-red-50 px-3 py-2 text-xs leading-5 text-red-700 dark:bg-red-950/30 dark:text-red-300"
        :title="bot.lastError"
      >
        {{ bot.lastError }}
      </p>

      <!-- 已分配功能列表：支持同 Bot 内拖拽排序及跨 Bot / 待分配池拖放 -->
      <section aria-label="已分配功能">
        <div class="mb-2 flex items-center justify-between gap-2">
          <h3 class="flex items-center gap-2 text-xs font-semibold text-slate-600 dark:text-slate-300">
            已分配功能
            <span class="rounded-full bg-slate-100 px-1.5 py-0.5 text-[10px] tabular-nums text-slate-600 dark:bg-slate-800 dark:text-slate-300">
              {{ modules.length }}
            </span>
          </h3>
          <span v-if="dragging" class="text-[11px] font-medium text-blue-600 dark:text-blue-400">可拖放至此</span>
        </div>

        <div
          class="bot-module-zone relative min-h-24 rounded-2xl border border-dashed border-slate-200 bg-slate-50/70 p-2.5 dark:border-slate-800 dark:bg-slate-950/40"
          :class="{ 'is-drop-active': dragging }"
        >
          <SortableList
            class="bot-module-list"
            :model-value="modules"
            :item-key="(item: TelegramBotModule) => item.id"
            group="telegram-modules"
            :pull="true"
            :put="true"
            direction="vertical"
            handle=".telegram-module-card"
            filter="button:not([data-drag-handle]), a, input, select, textarea, label, [role=combobox]"
            :disabled="disabled"
            :item-disabled="(item: TelegramBotModule) => busyModuleIds.has(item.id)"
            item-class="w-full"
            @update:model-value="(items: TelegramBotModule[]) => emit('updateModules', items)"
            @start="(item: TelegramBotModule) => emit('start', item)"
            @end="emit('end')"
          >
            <template #item="{ item }">
              <TelegramModuleCard
                :module="item"
                :bots="[]"
                :assigned-bot="bot"
                placement="assigned"
                :busy="disabled || busyModuleIds.has(item.id)"
                @unassign="(value) => emit('unassignModule', value)"
                @move="(module, direction) => emit('move', module, direction)"
              />
            </template>

            <template #empty>
              <div class="grid min-h-16 w-full place-content-center justify-items-center gap-1.5 px-2 py-2 text-center">
                <span
                  class="grid h-7 w-7 place-items-center rounded-lg bg-slate-100 text-slate-400 dark:bg-slate-800 dark:text-slate-500"
                >
                  <IconPlus :size="15" aria-hidden="true" />
                </span>
                <p class="text-xs text-slate-500 dark:text-slate-400">
                  {{ dragging ? '松手即可分配到此 Bot' : '拖入功能，或在右侧选择 Bot' }}
                </p>
              </div>
            </template>
          </SortableList>
        </div>
      </section>
    </div>

    <!-- 卡片底部操作区 -->
    <footer
      class="flex flex-wrap items-center gap-2 border-t border-slate-100 bg-slate-50/70 px-4 py-3 dark:border-slate-800 dark:bg-slate-950/30 sm:px-5"
    >
      <button
        type="button"
        class="inline-flex h-8 items-center gap-1.5 rounded-full bg-slate-100 px-3 text-xs font-medium text-slate-700 hover:bg-blue-50 hover:text-blue-700 disabled:opacity-40 dark:bg-slate-800 dark:text-slate-300 dark:hover:bg-blue-950/60 dark:hover:text-blue-300"
        :disabled="disabled || testing || !bot.configured"
        :aria-label="'测试' + bot.name + '连接'"
        @click="emit('test', bot)"
      >
        <IconRefresh :size="14" :class="{ 'motion-safe:animate-spin': testing }" aria-hidden="true" />
        {{ testing ? '测试中' : '测试连接' }}
      </button>
      <button
        type="button"
        class="inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-xs font-medium text-slate-600 hover:bg-slate-100 disabled:opacity-40 dark:text-slate-300 dark:hover:bg-slate-800"
        :disabled="disabled"
        @click="emit('edit', bot)"
      >
        <IconEdit :size="14" aria-hidden="true" />
        编辑配置
      </button>
      <button
        type="button"
        class="ml-auto inline-flex h-8 items-center gap-1 rounded-lg px-2 text-xs text-slate-500 hover:bg-red-50 hover:text-red-700 disabled:opacity-40 dark:text-slate-400 dark:hover:bg-red-950/40 dark:hover:text-red-300"
        :disabled="disabled"
        :aria-label="'删除' + bot.name"
        @click="emit('remove', bot)"
      >
        <IconTrash :size="14" aria-hidden="true" />
        删除
      </button>
    </footer>
  </article>
</template>

<style scoped>
.telegram-bot-card {
  width: 100%;
  max-width: 560px;
  justify-self: start;
  box-shadow:
    0 2px 15px rgb(15 23 42 / 0.04),
    0 0 1px rgb(15 23 42 / 0.08);
}
:global(.dark) .telegram-bot-card {
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.04),
    0 8px 24px rgb(0 0 0 / 0.22);
}
.telegram-bot-card.is-drag-target {
  @apply border-blue-200 dark:border-blue-500/40;
}
.bot-avatar {
  box-shadow: 0 3px 10px rgb(37 99 235 / 0.14);
}
.dot-success {
  @apply bg-emerald-500;
}
.dot-warning {
  @apply bg-amber-500;
}
.dot-error {
  @apply bg-red-500;
}
.dot-info {
  @apply bg-blue-500;
}
.dot-neutral {
  @apply bg-slate-400 dark:bg-slate-500;
}
.bot-meta-chip {
  @apply inline-flex items-center gap-1 rounded-lg bg-slate-100/90 px-2 py-1 text-[11px] font-medium text-slate-600 dark:bg-slate-800/80 dark:text-slate-300;
}
.bot-meta-chip.is-warning {
  @apply bg-amber-50 text-amber-800 dark:bg-amber-950/45 dark:text-amber-300;
}
.bot-module-zone.is-drop-active {
  @apply border-blue-400/90 bg-blue-50/45 ring-2 ring-blue-500/20 dark:border-blue-500/70 dark:bg-blue-950/25 dark:ring-blue-500/25;
}
/* 覆盖 SortableList 默认横向 flex，改为竖向拉伸并保持空列表可放置高度 */
.bot-module-list {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 0.5rem;
  min-height: 64px;
}
.status-success {
  @apply border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300;
}
.status-warning {
  @apply border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-300;
}
.status-error {
  @apply border-red-200 bg-red-50 text-red-700 dark:border-red-900 dark:bg-red-950/40 dark:text-red-300;
}
.status-info {
  @apply border-blue-200 bg-blue-50 text-blue-700 dark:border-blue-900 dark:bg-blue-950/40 dark:text-blue-300;
}
.status-neutral {
  @apply border-slate-200 bg-slate-100 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300;
}
@media (prefers-reduced-motion: no-preference) {
  .telegram-bot-card {
    transition:
      border-color 180ms ease,
      box-shadow 180ms ease,
      transform 180ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  .telegram-bot-card:hover {
    box-shadow: 0 8px 24px rgb(15 23 42 / 0.06);
  }
  :global(.dark) .telegram-bot-card:hover {
    box-shadow:
      inset 0 1px 0 rgb(255 255 255 / 0.06),
      0 10px 28px rgb(0 0 0 / 0.3);
  }
  .bot-module-zone,
  button {
    transition:
      background-color 150ms ease,
      border-color 150ms ease,
      box-shadow 150ms ease,
      transform 150ms ease;
  }
  button:not(:disabled):active {
    transform: scale(0.97);
  }
}
</style>
