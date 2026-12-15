<script setup lang="ts">
import { computed, ref } from 'vue'
import { IconAlertTriangle, IconCheck, IconDeviceDesktop, IconFolder, IconMovie, IconMusic, IconRefresh, IconSearch } from '@tabler/icons-vue'
import { filterLibraries, formatLibraryType, libraryIconKind, updateLibrarySelection, type MediaLibraryItem } from '../utils/mediaLibraries'

const selected = defineModel<string[]>({ required: true })
const props = withDefaults(defineProps<{
  libraries: MediaLibraryItem[]
  loading?: boolean
  disabled?: boolean
  refreshing?: boolean
  columns?: 2 | 3
  maxHeight?: string
  searchLabel?: string
  searchPlaceholder?: string
  legend?: string
  refreshLabel?: string
  selectAllLabel?: string
  clearLabel?: string
  showTypeLabel?: boolean
  optionClass?: string
  typeClass?: string
  missingIds?: string[]
  missingMessage?: string
  emptyText?: string
  noMatchText?: string
}>(), {
  columns: 2, searchLabel: '搜索媒体库', searchPlaceholder: '搜索媒体库', legend: '选择媒体库',
  refreshLabel: '刷新', selectAllLabel: '全选', clearLabel: '清空', missingIds: () => [],
  emptyText: '此服务器尚未返回媒体库。', noMatchText: '没有匹配的媒体库，试试其他关键词。',
})
const emit = defineEmits<{ refresh: [] }>()
const icons = { movies: IconMovie, tvshows: IconDeviceDesktop, music: IconMusic, folder: IconFolder }
const query = ref('')
const searching = computed(() => !!query.value.trim())
const visible = computed(() => filterLibraries(props.libraries, query.value))
const visibleIds = computed(() => visible.value.map(item => item.ItemId))
const checked = computed(() => new Set(selected.value))
const canClear = computed(() => searching.value ? visibleIds.value.some(id => checked.value.has(id)) : !!selected.value.length)
function select(ids: string[], value: boolean) {
  selected.value = updateLibrarySelection(selected.value, ids, value)
}
function clear() {
  if (searching.value) select(visibleIds.value, false)
  else selected.value = []
}
</script>

<template>
  <fieldset class="picker" :class="{ 'three-columns': columns === 3 }" :disabled="disabled || loading || refreshing" :aria-busy="loading || refreshing">
    <legend class="sr-only">{{ legend }}</legend>
    <div v-if="loading" role="status">
      <p>正在读取媒体库，已保存的选择会保留。</p>
      <div class="picker-grid skeleton" aria-hidden="true"><div v-for="n in 6" :key="n" /></div>
    </div>
    <template v-else>
      <div class="picker-tools">
        <label class="picker-search">
          <IconSearch :size="17" aria-hidden="true" />
          <input v-model="query" type="search" :aria-label="searchLabel" :placeholder="searchPlaceholder" @keydown.enter.prevent />
        </label>
        <button type="button" @click="emit('refresh')"><IconRefresh :size="15" aria-hidden="true" />{{ refreshing ? '读取中' : refreshLabel }}</button>
      </div>
      <div class="picker-actions">
        <span aria-live="polite">{{ searching ? `找到 ${visible.length} 个` : `已选 ${selected.length} / ${libraries.length}` }}</span>
        <div>
          <button type="button" :disabled="!visible.length" @click="select(visibleIds, true)">{{ searching ? '选择搜索结果' : selectAllLabel }}</button>
          <button type="button" :disabled="!canClear" @click="clear">{{ searching ? '清除搜索结果' : clearLabel }}</button>
        </div>
      </div>
      <div v-if="visible.length" class="picker-grid" :class="{ scrollable: maxHeight }" :style="{ maxHeight }">
        <label v-for="library in visible" :key="library.ItemId" class="picker-option" :class="[optionClass, { 'is-selected': checked.has(library.ItemId) }]">
          <span class="picker-check">
            <input type="checkbox" :value="library.ItemId" :checked="checked.has(library.ItemId)" @change="select([library.ItemId], ($event.target as HTMLInputElement).checked)" />
            <IconCheck :size="14" stroke="3" aria-hidden="true" />
          </span>
          <component :is="icons[libraryIconKind(library.CollectionType)]" class="picker-icon" :size="18" stroke="1.7" aria-hidden="true" />
          <span class="picker-info">
            <span>{{ library.Name }}</span>
            <span v-if="showTypeLabel" class="picker-type" :class="typeClass">{{ formatLibraryType(library.CollectionType) }}</span>
          </span>
        </label>
      </div>
      <p v-else class="picker-empty">{{ libraries.length ? noMatchText : emptyText }}</p>
      <div v-if="missingIds.length" role="alert" class="picker-warning">
        <IconAlertTriangle :size="16" aria-hidden="true" />
        <span>{{ missingMessage || `有 ${missingIds.length} 个已选媒体库不在当前服务中。` }}</span>
        <button type="button" @click="select(missingIds, false)">移除失效选择</button>
      </div>
    </template>
  </fieldset>
</template>

<style scoped>
.picker { min-width: 0; margin: 0; padding: 0; border: 0; color: rgb(var(--content-secondary)); font-size: 12px; line-height: 20px; }
.picker svg { flex: none; }
.picker-tools, .picker-actions, .picker-actions > div, .picker-search, .picker button { display: flex; align-items: center; gap: 12px; }
.picker-search { flex: 1; min-width: 0; padding: 0 12px; gap: 8px; border: 1px solid rgb(var(--line-default)); border-radius: 10px; background: rgb(var(--surface-card)); }
.picker-search:focus-within { border-color: rgb(var(--focus)); box-shadow: 0 0 0 3px rgb(var(--focus) / .12); }
.picker-search input { width: 100%; min-width: 0; height: 40px; background: transparent; color: rgb(var(--content-primary)); font-size: 14px; outline: none; }
.picker button { min-height: 34px; gap: 5px; color: rgb(var(--action-link)); font-weight: 550; }
.picker-actions { justify-content: space-between; flex-wrap: wrap; gap: 0 8px; margin: 6px 0; }
.picker button:disabled, .picker:disabled .picker-option { opacity: .55; cursor: not-allowed; }
.picker button:hover:enabled { text-decoration: underline; }
.picker-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.three-columns .picker-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.scrollable { overflow-y: auto; overscroll-behavior: contain; }
.picker-option, .skeleton > div { display: flex; align-items: center; min-width: 0; min-height: 46px; gap: 9px; padding: 9px 11px; border-radius: 10px; border: 1px solid rgb(var(--line-default)); color: rgb(var(--content-primary)); background: rgb(var(--surface-card)); cursor: pointer; }
.skeleton { margin-top: 10px; }
.skeleton > div { background: rgb(var(--surface-hover) / .6); border-color: transparent; }
.picker-info { display: grid; min-width: 0; font-size: 13px; font-weight: 500; overflow-wrap: anywhere; }
.picker-type { font-size: 11px; line-height: 17px; font-weight: 400; }
.picker-icon, .picker-type { color: rgb(var(--content-secondary)); }
.picker-option.is-selected { color: rgb(var(--selection-content)); border-color: rgb(var(--focus) / .38); background: rgb(var(--selection-surface)); }
.is-selected .picker-icon, .is-selected .picker-type { color: inherit; }
.picker-check { position: relative; display: grid; flex: none; place-items: center; width: 17px; height: 17px; border: 1px solid rgb(var(--line-control) / .75); border-radius: 5px; background: rgb(var(--surface-card)); color: transparent; }
.is-selected .picker-check { background: #2563eb; border-color: #2563eb; color: white; }
.picker-check input { position: absolute; inset: 0; width: 100%; height: 100%; margin: 0; opacity: 0; cursor: inherit; }
.picker-option:has(input:focus-visible) { outline: 2px solid rgb(var(--focus)); outline-offset: -2px; }
.picker-empty { padding: 16px 0; text-align: center; }
.picker-warning { display: flex; align-items: center; flex-wrap: wrap; gap: 2px 8px; background: rgb(var(--status-warning-surface)); color: rgb(var(--status-warning)); border-radius: 10px; padding: 9px 12px; margin-top: 12px; }
.picker-warning span { flex: 1 1 180px; }
@media (hover: hover) { .picker:enabled .picker-option:hover { border-color: rgb(var(--focus) / .7); } }
@media (max-width: 639px) {
  .picker-grid { grid-template-columns: minmax(0, 1fr); }
  .three-columns .picker-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .picker-search input { font-size: 16px; }
  .picker-option { gap: 7px; padding: 8px; }
  .picker button { min-height: 40px; }
}
@media (max-width: 359px) { .three-columns .picker-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
