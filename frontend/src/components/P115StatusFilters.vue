<script setup lang="ts">
import { IconSearch } from '@tabler/icons-vue'

defineProps<{ placeholder: string; issues: number; search: boolean }>()
const query = defineModel<string>('query', { required: true })
const onlyIssues = defineModel<boolean>('onlyIssues', { required: true })
</script>

<template>
  <div class="filters">
    <label v-if="search || query" class="drive-search">
      <IconSearch :size="16" aria-hidden="true" />
      <input v-model="query" type="search" :aria-label="placeholder" :placeholder="placeholder" />
    </label>
    <button v-if="issues || onlyIssues" type="button" :aria-pressed="onlyIssues" class="drive-link" @click="onlyIssues = !onlyIssues">{{ onlyIssues ? '显示全部' : `只看异常 (${issues})` }}</button>
  </div>
</template>

<style scoped>
.filters { display:flex; align-items:center; justify-content:space-between; gap:14px; flex-wrap:wrap; min-width:0; }
.drive-search { display:flex; flex:1 1 160px; max-width:320px; min-width:0; align-items:center; gap:8px; padding:0 12px; height:40px; font-size:13px; color:rgb(var(--content-secondary)); background:rgb(var(--surface-card)); border:1px solid rgb(var(--line-default)); border-radius:9px; }
.drive-search:focus-within { outline:2px solid rgb(var(--focus)); }
.drive-search input { min-width:0; width:100%; background:transparent; outline:none; color:rgb(var(--content-primary)); }
</style>
