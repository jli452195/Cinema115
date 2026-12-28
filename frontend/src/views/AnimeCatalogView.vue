<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter, type RouteLocationRaw } from 'vue-router'
import { IconBookmark, IconCalendar, IconCheck, IconChevronLeft, IconChevronRight, IconRefresh, IconSearch, IconSettings, IconX } from '@tabler/icons-vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import GardenAnimeCard from '../components/GardenAnimeCard.vue'
import AnibtAnimeCard from '../components/AnibtAnimeCard.vue'
import MikanAnimeCard from '../components/MikanAnimeCard.vue'
import AnimeProviderBrand from '../components/AnimeProviderBrand.vue'
import AnimeProviderButton from '../components/AnimeProviderButton.vue'
import AnimeCatalogCategories from '../components/AnimeCatalogCategories.vue'
import AnimeQuarterNavigation from '../components/AnimeQuarterNavigation.vue'
import SelectMenu from '../components/SelectMenu.vue'
import { portalToken, portalUser } from '../composables/usePortalAuth'
import { animeScroll, rememberAnimeQuery, rememberAnimeScroll } from '../composables/useAnimeDiscovery'
import { catalogCalendarPage, catalogDraft, catalogQuery, catalogSnapshot, catalogSeasonsSnapshot, rememberCatalogCalendarPage, rememberCatalogDraft, rememberCatalogQuery, requestCatalog, requestCatalogSeasons } from '../composables/useAnimeCatalog'
import { animeCatalogStatusSnapshot, requestAnimeCatalogStatuses } from '../composables/useAnimeCatalogStatus'
import { animeSubscriptionsVersion } from '../composables/useAnimeSubscriptionBrowser'
import { animeConfigMessage } from '../lib/anime-config-api'
import { animeProviders, type AnimeCatalogStatus, type AnimeProviderID, type AnimeCatalog, type AnimeCatalogSeasons, type GardenCatalogItem, type AnibtCatalogItem, type MikanCatalogItem } from '../types/animeCatalog'
import '../styles/animeDiscovery.css'

const props = defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()
const browserElement = ref<HTMLElement>(), viewportMinHeight = ref(0)
const compactViewport = window.matchMedia('(max-width: 639px)')
const compact = ref(compactViewport.matches)
function syncCompactLayout() { compact.value = compactViewport.matches }
const route = useRoute(), router = useRouter()
function shanghaiDate() { return new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date()) }
const calendarDate = ref(shanghaiDate())
const today = computed(() => new Date(`${calendarDate.value}T12:00:00Z`).getUTCDay() || 7)
const currentSeason = computed(() => `${calendarDate.value.slice(0, 4)}-${String(Math.floor((Number(calendarDate.value.slice(5, 7)) - 1) / 3) * 3 + 1).padStart(2, '0')}`)
let calendarTimer: ReturnType<typeof setTimeout> | undefined
function updateCalendarDate() {
  clearTimeout(calendarTimer)
  calendarDate.value = shanghaiDate()
  calendarTimer = setTimeout(updateCalendarDate, Date.parse(`${calendarDate.value}T00:00:00+08:00`) + 86400000 - Date.now() + 100)
}
const mikanLabels = ['周一', '周二', '周三', '周四', '周五', '周六', '周日', '剧场版', 'OVA']
const labels = computed(() => provider.value === 'anibt' ? [...mikanLabels.slice(0, 7), '未排播'] : provider.value === 'garden' ? [...mikanLabels.slice(0, 7), '网络动画', '韩国动画', '短片', '动态漫画', '成人'] : mikanLabels)
const provider = computed(() => typeof route.query.source === 'string' ? route.query.source : animeProviders[0].id)
const available = computed(() => provider.value === 'mikan' || provider.value === 'anibt' || provider.value === 'garden')
const providerName = computed(() => provider.value === 'anibt' ? 'AniBT' : provider.value === 'garden' ? 'Anime Garden' : '蜜柑')
const keyword = computed(() => typeof route.query.q === 'string' ? route.query.q.trim() : '')
const mode = computed(() => route.query.view === 'search' || route.query.view !== 'calendar' && !!keyword.value ? 'search' : 'calendar')
const season = computed(() => /^(20\d{2}|2100)-(01|04|07|10)$/.test(String(route.query.season)) ? String(route.query.season) : currentSeason.value)
const day = computed(() => route.query.day === 'all' ? 'all' : /^(?:[1-9]|1[0-2])$/.test(String(route.query.day)) && Number(route.query.day) <= labels.value.length ? Number(route.query.day) : season.value === currentSeason.value ? today.value : 'all')
const page = computed(() => /^\d{1,3}$/.test(String(route.query.page)) ? Math.max(1, Number(route.query.page)) : 1)
const input = ref(catalogDraft(provider.value as AnimeProviderID) ?? keyword.value), inputError = ref(''), inputElement = ref<HTMLInputElement>()
const searchOpen = ref(false), searchTrigger = ref<HTMLButtonElement>(), searchForm = ref<HTMLFormElement>(), controlSlot = ref<HTMLElement>(), searchScrim = ref<HTMLElement>()
const searchVisible = computed(() => !compact.value || searchOpen.value)
const catalogReturn = computed(() => ({ returnTo: route.fullPath }))
const providerOptions = animeProviders.map(site => ({ value: site.id, label: site.name, disabled: !site.available }))
let searchOpenScrollY = 0
function openSearch() {
  if (searchOpen.value) return
  // 在点按事件内立即聚焦，让手机浏览器同步唤起键盘。
  searchOpenScrollY = window.scrollY
  searchOpen.value = true
  inputElement.value?.focus({ preventScroll: true })
}
async function closeSearch(restoreFocus = true) {
  if (!searchOpen.value) return
  searchOpen.value = false
  inputError.value = ''
  inputElement.value?.blur()
  if (!restoreFocus) return
  await nextTick()
  searchTrigger.value?.focus({ preventScroll: true })
}
function dismissSearch(event: KeyboardEvent) {
  if (!compact.value || event.isComposing) return
  event.preventDefault()
  void closeSearch(true)
}
function onSearchOutsidePointer(event: PointerEvent) {
  if (!compact.value || !searchOpen.value) return
  if (event.target instanceof Node && (controlSlot.value?.contains(event.target) || searchScrim.value?.contains(event.target))) return
  void closeSearch(false)
}
function onSearchScroll() {
  if (!compact.value || !searchOpen.value) return
  if (Math.abs(window.scrollY - searchOpenScrollY) > 16) void closeSearch(false)
}
watch(() => compact.value && searchOpen.value, (active, _, onCleanup) => {
  if (!active) return
  document.addEventListener('pointerdown', onSearchOutsidePointer, true)
  window.addEventListener('scroll', onSearchScroll, { passive: true })
  onCleanup(() => {
    document.removeEventListener('pointerdown', onSearchOutsidePointer, true)
    window.removeEventListener('scroll', onSearchScroll)
  })
})
const result = ref<AnimeCatalog>(), loading = ref(false), error = ref('')
const seasonIndex = ref<AnimeCatalogSeasons>(), seasonsLoading = ref(false), seasonsError = ref('')
const key = computed(() => `${provider.value}:${mode.value}:${mode.value === 'calendar' ? season.value : keyword.value}`)
const scrollKey = computed(() => `catalog:${key.value}:${mode.value === 'calendar' ? day.value : 'search'}:${page.value}`)
const allItems = computed(() => {
  if (mode.value === 'search') return result.value?.items || []
  if (day.value !== 'all') return result.value?.days.find(group => group.day === day.value)?.items || []
  const unique = new Map<string, MikanCatalogItem | AnibtCatalogItem | GardenCatalogItem>()
  for (const group of result.value?.days || []) for (const item of group.items) if (!unique.has(item.id)) unique.set(item.id, item)
  return [...unique.values()]
})
const paginated = computed(() => mode.value === 'search' || day.value === 'all')
const items = computed(() => paginated.value ? allItems.value.slice((page.value - 1) * 20, page.value * 20) : allItems.value)
const categories = computed(() => {
  const weekdays = season.value === currentSeason.value ? Array.from({ length: 7 }, (_, offset) => {
    const weekday = (today.value - 1 + offset) % 7 + 1
    return { value: String(weekday), label: labels.value[weekday - 1]!, date: new Date(Date.parse(`${calendarDate.value}T12:00:00Z`) + offset * 86400000).toISOString().slice(0, 10) }
  }) : labels.value.slice(0, 7).map((label, index) => ({ value: String(index + 1), label }))
  const extra = labels.value.slice(7).map((label, index) => ({ value: String(index + 8), label })).filter(entry => provider.value !== 'garden' || String(day.value) === entry.value || result.value?.days.some(group => group.day === Number(entry.value) && group.items.length))
  const overview = { value: 'all', label: '本季收录' }
  return season.value === currentSeason.value ? [...weekdays, overview, ...extra] : [overview, ...weekdays, ...extra]
})
const categoryEntries = computed(() => {
  if (!result.value) return categories.value
  const counts = new Map<string, number>(), total = new Set<string>()
  for (const group of result.value.days) {
    counts.set(String(group.day), group.items.length)
    for (const item of group.items) total.add(item.id)
  }
  counts.set('all', total.size)
  return categories.value.map(entry => ({ ...entry, count: counts.get(entry.value) ?? 0 }))
})
const mikanItems = computed(() => result.value?.provider === 'mikan' ? items.value as MikanCatalogItem[] : [])
const gardenItems = computed(() => result.value?.provider === 'garden' ? items.value as GardenCatalogItem[] : [])
const anibtItems = computed(() => result.value?.provider === 'anibt' ? items.value as AnibtCatalogItem[] : [])
const pages = computed(() => Math.max(1, Math.ceil(allItems.value.length / 20)))
const subscriptionStates = ref<Record<string, AnimeCatalogStatus>>({}), statusError = ref('')
let statusController: AbortController | undefined, statusPending = false
let statusTimer: ReturnType<typeof setTimeout> | undefined
function loadStatuses(force = false) {
  clearTimeout(statusTimer); statusTimer = undefined
  statusController?.abort(); const active = new AbortController(); statusController = active
  statusPending = false
  subscriptionStates.value = animeCatalogStatusSnapshot(provider.value as AnimeProviderID, items.value.map(item => item.id)); statusError.value = ''
  if (!available.value || !items.value.length || !props.token || props.token !== portalToken.value || portalUser.value?.role !== 'admin') return
  const source = provider.value as AnimeProviderID, ids = items.value.map(item => item.id), token = props.token
  if (!force && ids.every(id => subscriptionStates.value[id])) return
  statusPending = true
  // Cards update immediately; rapid filter changes only check the final set.
  statusTimer = setTimeout(async () => {
    statusTimer = undefined
    if (active.signal.aborted || disposed || statusController !== active) return
    try {
      const states = await requestAnimeCatalogStatuses(token, source, ids, active.signal, force)
      if (!active.signal.aborted && !disposed && statusController === active) subscriptionStates.value = states
    } catch (reason) { if (!active.signal.aborted && !disposed && statusController === active && !(reason instanceof DOMException && reason.name === 'AbortError')) statusError.value = '订阅状态暂时无法核对' }
    finally { if (statusController === active) statusPending = false }
  }, 150)
}
function seasonLabel(value: string) { return `${value.slice(0, 4)} ${({ '01': '冬', '04': '春', '07': '夏', '10': '秋' } as Record<string, string>)[value.slice(5)]}季` }
const seasons = computed(() => {
  const values = new Set(seasonIndex.value?.seasons || [])
  // A historical bookmark may be readable even when absent from a site's recommended entries.
  if (result.value?.provider === provider.value && result.value.season === season.value && mode.value === 'calendar' && result.value.days.some(group => group.items.length)) values.add(season.value)
  return [...values].sort().reverse().map(value => ({ value, label: seasonLabel(value) }))
})
function selectSeason(value?: string) { if (value && value !== season.value) navigate({ view: 'calendar', season: value, day: 'all', page: undefined, item: undefined }) }
let seasonsController: AbortController | undefined
async function loadSeasons(refresh = false) {
  seasonsController?.abort(); const active = new AbortController(); seasonsController = active
  seasonIndex.value = undefined; seasonsError.value = ''; seasonsLoading.value = false
  if (!available.value || mode.value !== 'calendar' || !props.token || props.token !== portalToken.value || portalUser.value?.role !== 'admin') return
  const source = provider.value as AnimeProviderID
  seasonIndex.value = catalogSeasonsSnapshot(source)
  if (!refresh && seasonIndex.value && seasonIndex.value.expiresAt > Date.now()) return
  seasonsLoading.value = true
  try {
    const data = await requestCatalogSeasons(props.token, source, active.signal, refresh)
    if (!disposed && seasonsController === active && !active.signal.aborted) seasonIndex.value = data
  } catch (reason) { if (!disposed && seasonsController === active && !active.signal.aborted) seasonsError.value = animeConfigMessage(reason) }
  finally { if (!disposed && seasonsController === active) seasonsLoading.value = false }
}
let controller: AbortController | undefined, disposed = false, restoreFrame = 0, interactions = 0
let inPlaceNavigation: { fullPath: string } | undefined
const interact = () => { interactions++ }
function reserveViewport(top: number) {
  const el = browserElement.value
  if (el) viewportMinHeight.value = Math.max(0, top + innerHeight - (el.getBoundingClientRect().top + window.scrollY))
}
function pushInPlace(location: RouteLocationRaw) {
  const navigation = { fullPath: router.resolve(location).fullPath }
  if (navigation.fullPath === route.fullPath) return
  reserveViewport(window.scrollY)
  cancelAnimationFrame(restoreFrame)
  inPlaceNavigation = navigation
  void router.push(location).finally(() => { if (inPlaceNavigation === navigation) inPlaceNavigation = undefined })
}
function query(overrides: Record<string, string | undefined> = {}) {
  return { source: provider.value, view: mode.value, season: season.value, day: String(day.value), ...(keyword.value ? { q: keyword.value } : {}), ...(page.value > 1 ? { page: String(page.value) } : {}), ...overrides }
}
function navigate(overrides: Record<string, string | undefined>, keepViewport = true) {
  const location = { path: '/anime', query: query(overrides) }
  if (keepViewport) pushInPlace(location)
  else void router.push(location)
}
function switchProvider(id: AnimeProviderID) {
  if (!animeProviders.find(item => item.id === id)?.available || provider.value === id) return
  pushInPlace({ path: '/anime', query: { ...catalogQuery(id), source: id } })
}
function submit() {
  const value = input.value.trim()
  inputError.value = !value ? '请输入番剧名称' : Array.from(value).length > (provider.value === 'anibt' ? 120 : 128) || /[\u0000-\u001f\u007f]/.test(value) ? `名称最多 ${provider.value === 'anibt' ? 120 : 128} 个字符，不能含控制字符` : ''
  if (inputError.value) return
  if (compact.value) void closeSearch()
  if (mode.value === 'search' && keyword.value === value) { void load(true); return }
  if (mode.value === 'calendar' && day.value === 'all') rememberCatalogCalendarPage(provider.value as AnimeProviderID, season.value, page.value)
  navigate({ view: 'search', q: value, page: undefined, item: undefined })
}
function clearInput() {
  input.value = ''
  inputError.value = ''
  inputElement.value?.focus({ preventScroll: true })
}
function returnToCalendar() {
  input.value = ''
  inputError.value = ''
  const savedPage = day.value === 'all' ? catalogCalendarPage(provider.value as AnimeProviderID, season.value) : 1
  navigate({ view: 'calendar', q: undefined, page: savedPage > 1 ? String(savedPage) : undefined, item: undefined }, false)
  if (compact.value) searchTrigger.value?.focus({ preventScroll: true })
}
function savePosition() { rememberAnimeScroll(scrollKey.value, window.scrollY) }
async function restorePosition(target: string) {
  cancelAnimationFrame(restoreFrame)
  if (inPlaceNavigation?.fullPath === route.fullPath) return
  const top = animeScroll(target), interaction = interactions
  await nextTick()
  if (disposed || target !== scrollKey.value || interactions !== interaction) return
  reserveViewport(top)
  await nextTick()
  restoreFrame = requestAnimationFrame(() => { if (!disposed && target === scrollKey.value && interactions === interaction) window.scrollTo({ top, behavior: 'instant' }) })
}
async function load(refresh = false) {
  controller?.abort(); const active = new AbortController(); controller = active
  const requestedKey = key.value, position = scrollKey.value, interaction = interactions, keepViewport = inPlaceNavigation?.fullPath === route.fullPath
  error.value = ''; loading.value = false
  if (!available.value || !props.token || props.token !== portalToken.value || portalUser.value?.role !== 'admin') { result.value = undefined; return }
  result.value = catalogSnapshot(requestedKey)
  if (mode.value === 'search' && (!keyword.value || Array.from(keyword.value).length > (provider.value === 'anibt' ? 120 : 128) || /[\u0000-\u001f\u007f]/.test(keyword.value))) { result.value = undefined; if (keyword.value) error.value = '搜索名称格式不正确'; return }
  if (!refresh && !keepViewport) void restorePosition(position)
  if (result.value && result.value.expiresAt > Date.now() && !refresh) return
  loading.value = true
  try {
    const body = mode.value === 'calendar' ? { mode: 'calendar', season: season.value, refresh } : { mode: 'search', keyword: keyword.value, refresh }
    const data = await requestCatalog(props.token, provider.value as AnimeProviderID, requestedKey, body, active.signal)
    if (disposed || controller !== active || active.signal.aborted) return
    result.value = data
    if (!refresh && !keepViewport && interactions === interaction) void restorePosition(position)
  } catch (reason) { if (!active.signal.aborted && !disposed && controller === active) error.value = animeConfigMessage(reason) }
  finally { if (!disposed && controller === active) loading.value = false }
}
watch([key, () => portalUser.value?.id, () => portalUser.value?.role], () => { void load() }, { immediate: true })
watch([provider, mode, () => portalUser.value?.id, () => portalUser.value?.role], () => { void loadSeasons() }, { immediate: true })
watch([page, pages, paginated, result], () => {
  if (result.value && paginated.value && page.value > pages.value) void router.replace({ path: '/anime', query: query({ page: pages.value > 1 ? String(pages.value) : undefined }) })
})
watch([provider, keyword], ([site, value], [previousSite]) => {
  input.value = site === previousSite ? value : catalogDraft(site as AnimeProviderID) ?? value
  inputError.value = ''
})
watch(input, value => { if (available.value) rememberCatalogDraft(provider.value as AnimeProviderID, value) })
watch(scrollKey, value => { void restorePosition(value) })
watch([result, () => items.value.map(item => item.id).join(','), provider, animeSubscriptionsVersion, () => portalUser.value?.id, () => portalUser.value?.role], () => { void loadStatuses() }, { immediate: true })
function recheckStatuses() { if (document.visibilityState === 'visible') { updateCalendarDate(); if (!statusPending) void loadStatuses() } }
watch(() => route.fullPath, () => {
  if (route.name !== 'anime-discovery' || !available.value) return
  const canonical = Object.fromEntries(Object.entries(query()).filter((entry): entry is [string, string] => typeof entry[1] === 'string'))
  rememberAnimeQuery(canonical); rememberCatalogQuery(provider.value as AnimeProviderID, canonical)
}, { immediate: true })
onBeforeRouteUpdate(savePosition); onBeforeRouteLeave(savePosition)
onMounted(() => { compactViewport.addEventListener('change', syncCompactLayout); updateCalendarDate(); document.addEventListener('visibilitychange', recheckStatuses); window.addEventListener('focus', recheckStatuses); for (const event of ['wheel', 'touchstart', 'pointerdown', 'keydown']) window.addEventListener(event, interact, { passive: true }) })
onBeforeUnmount(() => { compactViewport.removeEventListener('change', syncCompactLayout); disposed = true; clearTimeout(calendarTimer); clearTimeout(statusTimer); controller?.abort(); seasonsController?.abort(); statusController?.abort(); document.removeEventListener('visibilitychange', recheckStatuses); window.removeEventListener('focus', recheckStatuses); cancelAnimationFrame(restoreFrame); for (const event of ['wheel', 'touchstart', 'pointerdown', 'keydown']) window.removeEventListener(event, interact) })
</script>

<template>
  <ManagementLayout mobile-section-heading title="动漫订阅" description="按站点找番，选择字幕组与订阅来源。" @logout="$emit('logout')">
    <template #mobile-actions>
      <RouterLink :to="{ path: '/anime/subscriptions', query: catalogReturn }" class="mobile-header-action catalog-plan-link" aria-label="订阅计划" title="订阅计划">
        <IconBookmark :size="20" aria-hidden="true" />
      </RouterLink>
      <RouterLink :to="{ path: '/anime/settings', query: catalogReturn }" class="mobile-header-action" aria-label="动漫订阅设置" title="动漫订阅设置">
        <IconSettings :size="20" aria-hidden="true" />
      </RouterLink>
    </template>
    <template #actions>
      <RouterLink :to="{ path: '/anime/settings', query: catalogReturn }" class="anime-refresh" aria-label="动漫订阅设置"><IconSettings :size="18" aria-hidden="true" />设置</RouterLink>
      <RouterLink to="/anime/subscriptions" class="anime-refresh" aria-label="我的订阅"><IconBookmark :size="18" aria-hidden="true" />我的订阅</RouterLink>
      <button type="button" class="anime-refresh" :disabled="!available || loading || mode === 'search' && !keyword" aria-label="刷新当前站点" @click="load(true)"><IconRefresh :size="18" aria-hidden="true" :class="{ 'animate-spin motion-reduce:animate-none': loading }" />刷新</button>
    </template>
    <div ref="browserElement" class="anime-browser" :style="viewportMinHeight ? { minHeight: `${viewportMinHeight}px` } : undefined">
      <div v-if="!compact" class="catalog-providers" role="group" aria-label="选择订阅站点"><AnimeProviderButton v-for="site in animeProviders" :key="site.id" :provider="site.id" :name="site.name" :available="site.available" :selected="provider === site.id" @select="switchProvider(site.id)" /></div>
      <div v-if="compact || available" ref="controlSlot" class="catalog-control-slot" :class="{ 'is-searching': compact && searchOpen }">
        <div v-if="compact" class="catalog-lead-collapse" :inert="searchOpen || undefined">
          <div class="catalog-lead-inner">
            <SelectMenu class="catalog-provider-select" variant="anime" :menu-min-width="184" :model-value="provider as AnimeProviderID" :options="providerOptions" label="选择订阅站点" @change="switchProvider">
              <template #trigger>
                <AnimeProviderBrand v-if="available" :provider="provider as AnimeProviderID" compact />
                <span v-else class="catalog-provider-fallback">选择站点</span>
              </template>
              <template #option="{ option }">
                <AnimeProviderBrand :provider="option.value" compact />
                <span class="sr-only">{{ option.label }}</span>
              </template>
              <template #option-end="{ option }">
                <IconCheck v-if="option.value === provider" :size="15" class="catalog-provider-check" aria-hidden="true" />
              </template>
            </SelectMenu>
            <template v-if="available">
              <AnimeQuarterNavigation v-if="mode === 'calendar'" compact :model-value="season" :options="seasons" :current-season="currentSeason" :provider-name="providerName" :placeholder="seasonLabel(season)" @change="selectSeason" />
              <button v-else type="button" class="catalog-calendar-toggle" @click="returnToCalendar"><IconCalendar :size="15" aria-hidden="true" /><span>返回{{ seasonLabel(season) }}</span></button>
            </template>
          </div>
        </div>
        <form v-if="available" ref="searchForm" id="catalog-site-search" class="anime-search-form catalog-search" role="search" :aria-label="`搜索${providerName}番剧`" @submit.prevent="submit" @keydown.esc="dismissSearch">
          <label for="anime-keyword" class="sr-only">{{ providerName }}番剧名称</label>
          <div class="anime-search-input">
            <IconSearch :size="compact ? 15 : 18" aria-hidden="true" />
            <input id="anime-keyword" ref="inputElement" v-model="input" type="search" :tabindex="compact && !searchOpen ? -1 : 0" :placeholder="compact ? '搜索番剧…' : `在${providerName}搜索番剧`" enterkeyhint="search" autocomplete="off" :aria-invalid="!!inputError" :aria-describedby="inputError ? 'catalog-input-error' : undefined" @focus="compact && openSearch()" />
            <button v-if="compact" ref="searchTrigger" type="button" class="catalog-search-trigger" :class="{ 'is-active-search': searchOpen }" :aria-label="`在${providerName}搜索番剧`" :aria-expanded="searchOpen" aria-controls="catalog-site-search" :tabindex="searchOpen ? -1 : 0" @click="openSearch">
              <span>{{ mode === 'search' && keyword ? keyword : '搜索番剧…' }}</span>
            </button>
            <button v-if="input && searchVisible" type="button" class="anime-input-clear" aria-label="清空输入" @pointerdown.prevent @click="clearInput"><IconX :size="compact ? 14 : 17" aria-hidden="true" /></button>
            <button v-if="compact && searchOpen && input.trim()" type="submit" class="catalog-inline-submit" @pointerdown.prevent>搜索</button>
          </div>
          <button v-if="!compact" type="submit" class="anime-search-submit">搜索</button>
          <div v-if="compact" class="catalog-cancel-expand" :inert="!searchOpen || undefined">
            <div class="catalog-cancel-inner">
              <button type="button" class="catalog-search-close" @pointerdown.prevent @click="closeSearch(true)">取消</button>
            </div>
          </div>
        </form>
      </div>
      <div v-if="compact" ref="searchScrim" class="catalog-search-scrim" :class="{ 'is-active': searchOpen }" aria-hidden="true" @click.prevent.stop="closeSearch(false)"></div>
      <template v-if="available">
        <p v-if="inputError && searchVisible" id="catalog-input-error" role="alert" class="anime-context text-red-600">{{ inputError }}</p>
        <div v-if="!compact" class="catalog-controls">
          <AnimeQuarterNavigation v-if="mode === 'calendar'" :model-value="season" :options="seasons" :current-season="currentSeason" :provider-name="providerName" :placeholder="seasonLabel(season)" @change="selectSeason" />
          <template v-else><button type="button" class="catalog-calendar-toggle" @click="returnToCalendar"><IconCalendar :size="17" aria-hidden="true" />季度浏览</button><span class="anime-context catalog-scope">{{ providerName }}搜索结果</span></template>
        </div>
        <p v-if="mode === 'calendar' && (!compact || seasonsError || seasonsLoading)" class="catalog-range"><span v-if="!compact">{{ providerName }}季度收录，范围以原站为准。</span><span v-if="seasonsError">季度目录暂时无法更新。<button type="button" :disabled="seasonsLoading" @click="loadSeasons(true)">重试目录</button></span><span v-else-if="seasonsLoading">正在读取季度目录…</span></p>
        <AnimeCatalogCategories v-if="mode === 'calendar'" :compact="compact" :entries="categoryEntries" :model-value="String(day)" :label="`${providerName}日历分类`" :today="season === currentSeason ? String(today) : undefined" @select="value => navigate({ day: value, page: undefined, item: undefined })" />
        <div class="anime-results-heading"><h2>{{ mode === 'calendar' ? day === 'all' ? `${seasonLabel(season)}收录` : labels[day - 1] : keyword ? `${compact ? providerName + ' · ' : ''}“${keyword}”的搜索结果` : `搜索${providerName}番剧` }}<span v-if="result" class="catalog-count">{{ allItems.length }} 部</span></h2><div class="catalog-result-tools"><span v-if="result" class="catalog-updated">读取于 {{ new Date(result.fetchedAt).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) }}</span><button v-if="compact" type="button" class="anime-refresh catalog-inline-refresh" :disabled="loading || mode === 'search' && !keyword" aria-label="刷新当前站点" @click="load(true)"><IconRefresh :size="17" aria-hidden="true" :class="{ 'animate-spin motion-reduce:animate-none': loading }" /></button></div></div>
        <div class="anime-feedback" :class="{ 'has-feedback': error || loading && result || result && result.expiresAt <= Date.now() }" role="status" aria-live="polite"><template v-if="error"><span>{{ error }}{{ result ? '，已保留上次结果。' : '' }}</span><button type="button" :disabled="loading" @click="load(true)">重试</button></template><span v-else-if="loading && result">正在更新{{ providerName }}资料…</span><span v-else-if="result && result.expiresAt <= Date.now()">当前为缓存资料。</span></div>
        <div v-if="loading && !result" class="anime-grid" :aria-label="`正在读取${providerName}番剧`" aria-busy="true"><div v-for="index in 8" :key="index" class="anime-skeleton" aria-hidden="true"><div></div><span></span><span></span><span></span><span v-if="provider === 'anibt'"></span></div></div>
        <div v-else-if="items.length" class="anime-grid" :aria-label="`${providerName}番剧列表`" :aria-busy="loading"><GardenAnimeCard v-for="(item, index) in gardenItems" :key="`garden:${item.id}`" :item="item" :return-to="route.fullPath" :subscription="subscriptionStates[item.id]" :priority="index < 4" /><AnibtAnimeCard v-for="(item, index) in anibtItems" :key="`anibt:${item.id}`" :item="item" :return-to="route.fullPath" :subscription="subscriptionStates[item.id]" :priority="index < 4" /><MikanAnimeCard v-for="(item, index) in mikanItems" :key="item.id" :item="item" :return-to="route.fullPath" :subscription="subscriptionStates[item.id]" :priority="index < 4" /></div>
        <div v-else-if="!error" class="anime-empty"><component :is="mode === 'calendar' ? IconCalendar : IconSearch" :size="30" aria-hidden="true" /><h3>{{ mode === 'calendar' ? '当前分类暂无条目' : keyword ? `${providerName}未找到相关番剧` : `在${providerName}查找想追的番剧` }}</h3><p>{{ mode === 'calendar' ? '可以切换分类、季度，或搜索番剧名称。' : '试试原名、简称或更短的关键词。' }}</p></div>
        <p v-if="statusError" class="catalog-status-error" role="status">{{ statusError }}<button type="button" @click="loadStatuses(true)">重新核对</button></p>
        <p v-if="mode === 'search' && result?.provider === 'anibt' && result.truncated" class="anime-context">AniBT 最多返回 50 部搜索结果，请缩小关键词范围。</p>
        <p v-if="mode === 'search' && result?.provider === 'garden' && result.truncated" class="anime-context">Anime Garden 最多显示 100 部搜索结果，请缩小关键词范围。</p>
        <p v-if="mode === 'calendar' && result?.provider === 'anibt' && result.truncated" class="anime-context">原站仅返回本季部分条目，当前可浏览 {{ result.items.length }} / {{ result.total }} 部。</p>
        <nav v-if="paginated && pages > 1" class="anime-pagination" :aria-label="`${providerName}${mode === 'search' ? '搜索' : '季度'}分页`"><button type="button" :disabled="page <= 1" :aria-label="`${mode === 'search' ? '搜索' : '季度'}上一页`" @click="navigate({ page: page > 2 ? String(page - 1) : undefined, item: undefined }, false)"><IconChevronLeft :size="18" aria-hidden="true" />上一页</button><span>{{ page }} / {{ pages }}</span><button type="button" :disabled="page >= pages" :aria-label="`${mode === 'search' ? '搜索' : '季度'}下一页`" @click="navigate({ page: String(page + 1), item: undefined }, false)">下一页<IconChevronRight :size="18" aria-hidden="true" /></button></nav>
      </template>
      <div v-else class="anime-empty"><h3>该站点暂未接入</h3><p>请在上方明确选择可用站点。</p></div>
    </div>
  </ManagementLayout>
</template>

<style scoped>
.anime-browser { container: anime-catalog / inline-size; overflow-anchor: none; }
.anime-browser .anime-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 18px 12px; }
.anime-grid > :nth-child(4n + 1) { --poster-tilt: -4deg; }
.anime-grid > :nth-child(4n + 2) { --poster-tilt: 3deg; }
.anime-grid > :nth-child(4n + 3) { --poster-tilt: -2deg; }
.anime-grid > :nth-child(4n + 4) { --poster-tilt: 4deg; }
.anime-skeleton { padding: 4px 4px 7px; border-radius: 14px; background: #fff; box-shadow: 0 0 0 1px rgb(148 163 184 / .2); }
.anime-skeleton > div { border-radius: 10px; }
.anime-skeleton > span { height: 18px; width: 85%; margin: 2px 4px 0; }
.anime-skeleton > span:nth-child(2) { height: 36px; margin-top: 8px; }
.anime-skeleton > span:nth-child(3) { width: 65%; }
.anime-skeleton > span:nth-child(4) { margin-top: 6px; }
.anime-skeleton > span:last-child { height: 18px; width: 55%; }
.dark .anime-skeleton { background: rgb(var(--color-slate-800)); }
@container anime-catalog (min-width: 480px) { .anime-browser .anime-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@container anime-catalog (min-width: 600px) { .anime-browser .anime-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 20px 14px; } }
@container anime-catalog (min-width: 960px) { .anime-browser .anime-grid { grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 22px 16px; } }
@container anime-catalog (min-width: 1360px) { .anime-browser .anime-grid { grid-template-columns: repeat(8, minmax(0, 1fr)); } }
.catalog-providers { display: flex; gap: 10px; flex-wrap: wrap; margin-bottom: 22px; }
.catalog-control-slot { display: contents; }
.catalog-search { max-width: 740px; }
.catalog-controls { display: flex; gap: 12px; flex-wrap: wrap; align-items: center; margin-top: 22px; }
.catalog-calendar-toggle { display: inline-flex; min-height: 44px; align-items: center; gap: 7px; border-radius: 10px; padding: 0 12px; background: rgb(148 163 184 / .08); color: rgb(var(--color-slate-600)); font-size: 12px; }
.catalog-calendar-toggle[aria-pressed="true"] { color: #2563eb; font-weight: 500; }
.catalog-range { display: flex; flex-wrap: wrap; align-items: center; gap: 0 12px; margin-top: 8px; min-height: 24px; font-size: 11px; color: rgb(var(--color-slate-500)); }
.catalog-range button { padding: 6px; color: #2563eb; }
.catalog-count { margin-left: 10px; font-size: 12px; color: rgb(var(--color-slate-500)); font-weight: 400; }
.catalog-updated { font-size: 11px; color: rgb(var(--color-slate-500)); }
.catalog-scope { margin: 0; }
.catalog-status-error { display: flex; align-items: center; gap: 12px; margin-top: 12px; font-size: 12px; color: rgb(var(--color-slate-500)); }
.catalog-status-error button { min-height: 44px; color: #2563eb; }
.dark .catalog-status-error button { color: #93c5fd; }
.dark .catalog-calendar-toggle[aria-pressed="true"] { color: #93c5fd; }
.dark .catalog-range button { color: #93c5fd; }
.catalog-calendar-toggle:focus-visible { outline: 2px solid #60a5fa; outline-offset: 2px; }
@media (max-width: 639px) {
  .anime-browser { padding-top: 6px; }
  /* 同一排连续形变容器：搜索展开时左侧站点与季度平滑收缩退让，同一颗胶囊向左伸展。 */
  .catalog-control-slot { position: relative; z-index: 25; display: flex; align-items: center; height: 40px; margin-bottom: 4px; }
  .catalog-lead-collapse {
    display: grid;
    grid-template-columns: 1fr;
    flex: none;
    margin-right: 7px;
    opacity: 1;
    transform: translateX(0);
    transition:
      grid-template-columns 260ms cubic-bezier(.22, 1, .36, 1),
      margin-right 260ms cubic-bezier(.22, 1, .36, 1),
      opacity 170ms ease,
      transform 260ms cubic-bezier(.22, 1, .36, 1);
  }
  .catalog-lead-inner { overflow: hidden; display: flex; align-items: center; gap: 7px; white-space: nowrap; }
  .catalog-control-slot.is-searching .catalog-lead-collapse {
    grid-template-columns: 0fr;
    margin-right: 0;
    opacity: 0;
    transform: translateX(-10px);
    pointer-events: none;
  }
  /* 站点切换去除外框，仅保留原品牌 Logo 与小箭头，悬停或展开时显露柔底。 */
  .catalog-provider-select { flex: none; }
  .catalog-provider-select :deep(.select-menu-control) {
    min-height: 40px;
    height: 40px;
    gap: 3px;
    padding: 0 4px 0 2px;
    border: 0;
    border-radius: 12px;
    background: transparent;
    box-shadow: none;
  }
  .catalog-provider-select :deep(.select-menu-control:hover:not(:disabled)),
  .catalog-provider-select :deep(.select-menu-control[aria-expanded=true]) {
    background: rgb(148 163 184 / .13);
    box-shadow: none;
    transform: none;
  }
  .catalog-provider-select :deep(.select-menu-control > svg) { width: 14px; height: 14px; color: rgb(var(--content-secondary)); }
  .catalog-provider-select :deep(.select-menu-panel) {
    padding: 6px;
    border-radius: 18px;
    border-color: var(--glass-edge);
    background: var(--glass-panel-background);
    -webkit-backdrop-filter: var(--glass-panel-filter);
    backdrop-filter: var(--glass-panel-filter);
  }
  .catalog-provider-select :deep(.select-menu-option) { min-height: 44px; padding: 6px 10px; border-radius: 12px; }
  .catalog-provider-check { margin-inline-start: auto; flex: none; color: rgb(var(--selection-content)); }
  .catalog-provider-fallback { font-size: 13px; font-weight: 600; color: rgb(var(--content-primary)); }
  .catalog-lead-inner .catalog-calendar-toggle {
    flex: none;
    min-height: 36px;
    height: 36px;
    gap: 4px;
    padding: 0 10px;
    border-radius: 999px;
    background: rgb(148 163 184 / .13);
    color: rgb(var(--selection-content));
    font-size: 12px;
    font-weight: 600;
    white-space: nowrap;
  }
  .dark .catalog-lead-inner .catalog-calendar-toggle { background: rgb(148 163 184 / .15); }
  .catalog-calendar-toggle > span { overflow: hidden; text-overflow: ellipsis; }
  .catalog-calendar-toggle > svg { flex: none; }
  .catalog-plan-link { --mobile-header-action-color: rgb(var(--selection-content)); }
  .anime-refresh { min-width: 44px; min-height: 44px; padding-inline: 8px; }
  /* 同一颗 36px 搜索胶囊：常态与展开态同高同圆角，消除突兀跳变。 */
  .catalog-search { flex: 1 1 auto; min-width: 0; max-width: none; gap: 0; align-items: center; }
  .catalog-search .anime-search-input {
    position: relative;
    height: 36px;
    gap: 6px;
    padding: 0 5px 0 11px;
    border: 0;
    border-radius: 999px;
    background: rgb(148 163 184 / .13);
    box-shadow: 0 0 0 1px transparent;
    color: rgb(var(--content-secondary));
    transition: background-color 240ms ease, box-shadow 240ms ease, color 200ms ease;
  }
  .dark .catalog-search .anime-search-input { background: rgb(148 163 184 / .15); }
  .catalog-control-slot.is-searching .catalog-search .anime-search-input {
    background: rgb(var(--surface-card));
    box-shadow: 0 1px 2px rgb(15 23 42 / .06), 0 0 0 1px rgb(148 163 184 / .28);
    color: rgb(var(--content-primary));
  }
  .dark .catalog-control-slot.is-searching .catalog-search .anime-search-input {
    background: rgb(var(--surface-elevated));
    box-shadow: 0 2px 8px rgb(0 0 0 / .32), 0 0 0 1px rgb(255 255 255 / .15);
  }
  .catalog-search .anime-search-input:focus-within { border-color: transparent; }
  .catalog-search input { height: 34px; font-size: 13.5px; color: rgb(var(--content-primary)); opacity: 0; pointer-events: none; }
  .catalog-control-slot.is-searching .catalog-search input { opacity: 1; pointer-events: auto; }
  .catalog-search input::placeholder { color: rgb(var(--content-secondary)); opacity: .85; }
  /* iOS Safari 输入框维持 16px 防自动缩放，同时保持与其他平台一致的视觉字号。 */
  @supports (-webkit-touch-callout: none) {
    .catalog-search input { font-size: 16px; transform: scale(.84375); transform-origin: left center; width: 118.5%; }
  }
  .catalog-search-trigger {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    padding: 0 11px 0 32px;
    border-radius: 999px;
    background: transparent;
    color: rgb(var(--content-secondary));
    font-size: 13.5px;
    font-weight: 500;
    text-align: left;
    white-space: nowrap;
  }
  .catalog-search-trigger > span { overflow: hidden; text-overflow: ellipsis; }
  .catalog-search-trigger.is-active-search { opacity: 0; pointer-events: none; }
  .catalog-search .anime-input-clear { width: 26px; height: 26px; border-radius: 50%; color: rgb(var(--content-secondary)); }
  .catalog-search .anime-input-clear:active { background: rgb(var(--surface-hover)); }
  .catalog-inline-submit {
    display: inline-flex;
    flex: none;
    height: 28px;
    align-items: center;
    justify-content: center;
    padding: 0 9px;
    border-radius: 999px;
    background: transparent;
    color: rgb(var(--selection-content));
    font-size: 12.5px;
    font-weight: 650;
    white-space: nowrap;
  }
  .catalog-inline-submit:active { background: rgb(var(--selection-surface)); }
  .catalog-cancel-expand {
    display: grid;
    grid-template-columns: 0fr;
    flex: none;
    margin-left: 0;
    opacity: 0;
    transition:
      grid-template-columns 260ms cubic-bezier(.22, 1, .36, 1),
      margin-left 260ms cubic-bezier(.22, 1, .36, 1),
      opacity 180ms ease;
  }
  .catalog-cancel-inner { overflow: hidden; display: flex; align-items: center; }
  .catalog-control-slot.is-searching .catalog-cancel-expand { grid-template-columns: 1fr; margin-left: 6px; opacity: 1; }
  .catalog-search-close {
    display: inline-flex;
    flex: none;
    min-width: 38px;
    height: 36px;
    align-items: center;
    justify-content: center;
    padding-inline: 5px;
    border-radius: 999px;
    color: rgb(var(--content-secondary));
    font-size: 13px;
    font-weight: 500;
    white-space: nowrap;
  }
  .catalog-search-close:active { background: rgb(var(--surface-hover)); }
  /* 极淡全屏防误触遮罩：层级在搜索栏之下、列表之上，点击任意处安全收起不误触海报。 */
  .catalog-search-scrim {
    position: fixed;
    inset: 0;
    z-index: 24;
    background: rgb(15 23 42 / .10);
    opacity: 0;
    pointer-events: none;
    transition: opacity 200ms ease;
  }
  .dark .catalog-search-scrim { background: rgb(0 0 0 / .32); }
  .catalog-search-scrim.is-active { opacity: 1; pointer-events: auto; }
  #catalog-input-error { position: relative; z-index: 25; }
  .catalog-range { margin-top: 4px; }
  .anime-results-heading { margin-top: 0; column-gap: 8px; }
  .catalog-result-tools { display: flex; align-items: center; }
  .catalog-inline-refresh { margin-right: -6px; }
  .anime-feedback:not(.has-feedback) { min-height: 0; padding-bottom: 0; }
}
@media (max-width: 359px) {
  .catalog-lead-collapse { margin-right: 5px; }
  .catalog-lead-inner { gap: 5px; }
  .catalog-search-trigger { font-size: 12.5px; }
}
@media (prefers-reduced-motion: reduce) {
  .catalog-lead-collapse, .catalog-cancel-expand, .catalog-search .anime-search-input, .catalog-search-scrim { transition: none; }
}
</style>
