<script setup lang="ts">
import FloatingDialog from './FloatingDialog.vue'
import LibraryPicker from './LibraryPicker.vue'
import { missingLibraryIds, type MediaLibraryItem } from '../utils/mediaLibraries'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { memberRequest } from '../types/memberPlayback'

const props = defineProps<{ token: string }>()
const emit = defineEmits<{ stateChange: [state: { loaded: boolean; selectedCount: number; error: string }] }>()
const initialLibraryIds = ref<string[]>([])
const libraryIds = ref<string[]>([])
const libraries = ref<MediaLibraryItem[]>([])
const busy = ref(false), saving = ref(false), loaded = ref(false), libraryLoading = ref(false), libraryLoaded = ref(false)
const error = ref(''), notice = ref('')
const dialog = ref<InstanceType<typeof FloatingDialog>>()
const continueButton = ref<HTMLButtonElement>()
const editorOpen = ref(false), confirmClose = ref(false)
const lifecycle = new AbortController()
const missingLibraries = computed(() => libraryLoaded.value ? missingLibraryIds(libraryIds.value, libraries.value) : [])
const savedMissingCount = computed(() => libraryLoaded.value ? missingLibraryIds(initialLibraryIds.value, libraries.value).length : 0)
const savedLibraries = computed(() => {
  const saved = new Set(initialLibraryIds.value)
  return libraries.value.filter(library => saved.has(library.ItemId))
})
const isDirty = computed(() => {
  if (libraryIds.value.length !== initialLibraryIds.value.length) return true
  const saved = new Set(initialLibraryIds.value)
  return libraryIds.value.some(id => !saved.has(id))
})
watch([loaded, libraryLoaded, initialLibraryIds, error], () => emit('stateChange', { loaded: loaded.value, selectedCount: initialLibraryIds.value.length, error: loaded.value && libraryLoaded.value ? '' : error.value }))

function reset() { libraryIds.value = [...initialLibraryIds.value]; confirmClose.value = false }
function openEditor() {
  if (editorOpen.value) return
  reset()
  notice.value = ''
  editorOpen.value = true
}
function closeEditor() {
  editorOpen.value = false
  confirmClose.value = false
}
function continueEditing() {
  confirmClose.value = false
  dialog.value?.body?.closest('dialog')?.querySelector<HTMLButtonElement>('[data-sheet-close]')?.focus({ preventScroll: true })
}
function beforeDismiss() {
  if (saving.value) return 'blocked'
  if (confirmClose.value) {
    continueEditing()
    return 'blocked'
  }
  if (!isDirty.value) return 'dismiss'
  confirmClose.value = true
  void nextTick(() => continueButton.value?.focus({ preventScroll: true }))
  return 'blocked'
}
function requestClose() {
  if (beforeDismiss() === 'dismiss') closeEditor()
}
function discardAndClose() { reset(); closeEditor() }
async function loadLibraries() {
  if (libraryLoading.value) return
  libraryLoading.value = true; error.value = ''
  try {
    const data = await memberRequest(props.token, lifecycle.signal, '/libraries')
    if (lifecycle.signal.aborted) return
    libraries.value = data.libraries || []; libraryLoaded.value = true
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '媒体库读取失败'
  } finally { libraryLoading.value = false }
}
async function load() {
  if (busy.value) return
  busy.value = true; error.value = ''
  try {
    const data = await memberRequest(props.token, lifecycle.signal, '/settings')
    if (lifecycle.signal.aborted) return
    initialLibraryIds.value = [...data.settings.libraryIds]; reset(); loaded.value = true
    await loadLibraries()
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '设置读取失败'
  } finally { busy.value = false }
}
async function save() {
  if (busy.value || libraryLoading.value || confirmClose.value || !loaded.value || !libraryLoaded.value || missingLibraries.value.length || !isDirty.value) return
  busy.value = true; saving.value = true; error.value = ''; notice.value = ''
  try {
    const data = await memberRequest(props.token, lifecycle.signal, '/registration-settings', { libraryIds: [...libraryIds.value] })
    if (lifecycle.signal.aborted) return
    initialLibraryIds.value = [...data.settings.libraryIds]; reset()
    notice.value = '已保存，仅用于之后创建的新账号。'
    closeEditor()
  } catch (reason) {
    if (!lifecycle.signal.aborted) error.value = reason instanceof Error ? reason.message : '保存失败'
  } finally { busy.value = false; saving.value = false }
}
defineExpose({ openEditor })
onMounted(() => { void load() })
onBeforeUnmount(() => lifecycle.abort())
</script>

<template>
  <section class="invite-card invite-theme invite-library-summary" aria-labelledby="registration-library-heading">
    <div class="invite-section-heading">
      <div class="invite-library-info">
        <h2 id="registration-library-heading" class="invite-title-with-icon"><svg aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M8 4v16M16 4v16M3 9h5M3 15h5M16 9h5M16 15h5"/></svg>默认媒体库</h2>
        <p class="invite-library-count">{{ loaded ? `已选 ${initialLibraryIds.length} 个媒体库` : error ? '设置暂不可用' : '正在读取设置' }}</p>
        <div v-if="savedLibraries.length" class="invite-library-preview"><span v-for="library in savedLibraries.slice(0, 6)" :title="library.Name" :key="library.ItemId">{{ library.Name }}</span><span v-if="savedLibraries.length > 6">另 {{ savedLibraries.length - 6 }} 个</span></div>
      </div>
      <button type="button" class="invite-button invite-button-text" aria-haspopup="dialog" @click="openEditor">编辑</button>
    </div>
    <p class="invite-muted invite-caption">仅在邀请注册和创建播放子账号时应用一次。已有用户的权限由 Emby 管理。</p>
    <p v-if="loaded && !initialLibraryIds.length" class="invite-message invite-message-warning">尚未选择媒体库，邀请注册和新建子账号已暂停。</p>
    <p v-if="savedMissingCount" class="invite-message invite-message-warning">有 {{ savedMissingCount }} 个已选媒体库失效，请编辑检查。</p>
    <p v-if="error && !editorOpen" role="alert" class="invite-message invite-message-error">{{ error }}<button type="button" class="invite-button invite-button-text" :disabled="busy || libraryLoading" @click="loaded ? loadLibraries() : load()">重试</button></p>
    <p v-if="notice && !editorOpen" role="status" class="invite-message invite-message-success">{{ notice }}</p>
  </section>
  <FloatingDialog v-if="editorOpen" ref="dialog" class="invite-dialog invite-theme" title="新账号的默认媒体库"
    heading-i-d="library-dialog-title" aria-describedby="library-dialog-description" close-label="关闭媒体库设置"
    :before-dismiss="beforeDismiss" :close-disabled="saving" @close="closeEditor">
    <template #header>
      <p id="library-dialog-description" class="invite-muted invite-caption">仅用于新账号创建，后续权限由 Emby 管理。</p>
    </template>
    <LibraryPicker v-if="libraryLoaded || busy || libraryLoading" v-model="libraryIds" :libraries="libraries"
      :loading="!libraryLoaded" :refreshing="libraryLoading && libraryLoaded" :disabled="busy || confirmClose"
      :columns="3" show-type-label option-class="invite-library-option" type-class="invite-library-type"
      legend="新账号可访问的媒体库" select-all-label="选择当前全部" :missing-ids="missingLibraries"
      empty-text="Emby 尚未返回媒体库，请添加媒体库后刷新。" @refresh="loadLibraries" />
    <p v-if="!libraryIds.length && loaded && libraryLoaded" class="invite-message invite-message-warning">保存空选择会暂停邀请注册和新建子账号，已有用户不受影响。</p>
    <p v-if="error" role="alert" class="invite-message invite-message-error">{{ error }}<button type="button" class="invite-button invite-button-text" :disabled="busy || libraryLoading" @click="loaded ? loadLibraries() : load()">重试</button></p>
    <template #footer>
      <footer class="invite-dialog-footer">
        <template v-if="confirmClose"><p role="status" class="invite-caption">有未保存的修改，是否放弃？</p><div class="invite-dialog-actions"><button ref="continueButton" type="button" class="invite-button invite-button-secondary" @click="continueEditing">继续编辑</button><button type="button" class="invite-button invite-button-danger" @click="discardAndClose">放弃并关闭</button></div></template>
        <template v-else><p class="invite-muted invite-caption">{{ isDirty ? '未保存，注册仍使用已保存的模板' : '修改不会影响已有用户权限' }}</p><div class="invite-dialog-actions"><button type="button" class="invite-button invite-button-secondary" :disabled="saving" @click="requestClose">取消</button><button type="button" class="invite-button invite-button-primary" @click="save" :disabled="busy || libraryLoading || !loaded || !libraryLoaded || !!missingLibraries.length || !isDirty">{{ saving ? '保存中' : !libraryIds.length && loaded ? '保存并暂停注册' : '保存更改' }}</button></div></template>
      </footer>
    </template>
  </FloatingDialog>
</template>
