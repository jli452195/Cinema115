import { createRouter, createWebHistory } from 'vue-router'
import { animeRememberedQuery } from './composables/useAnimeDiscovery'
import { rememberedDashboardHome } from './utils/dashboardPreferences'
import { dashboardScrollPosition, isDashboardPath, prepareDashboardNavigation } from './utils/dashboardBrowseState'
import { ensurePortalSession, portalAuthError, portalBrowseRoutes, portalToken, portalUser } from './composables/usePortalAuth'

const DashboardView = () => import('./views/DashboardView.vue')
const SearchView = () => import('./views/SearchView.vue')
const CollectionView = () => import('./views/CollectionView.vue')
const PersonView = () => import('./views/PersonView.vue')
const MediaDetailView = () => import('./views/MediaDetailView.vue')
const HomeView = () => import('./views/HomeView.vue')
const P115View = () => import('./views/P115View.vue')
const ShareView = () => import('./views/ShareView.vue')
const CloudDownloadView = () => import('./views/CloudDownloadView.vue')
const FolderMonitorView = () => import('./views/FolderMonitorView.vue')
const DownloadOrganizeView = () => import('./views/DownloadOrganizeView.vue')
const TelegramView = () => import('./views/TelegramView.vue')
const TelegramUserView = () => import('./views/TelegramUserView.vue')
const LogsView = () => import('./views/LogsView.vue')
const EmbyView = () => import('./views/EmbyView.vue')
const EmbyRefreshView = () => import('./views/EmbyRefreshView.vue')
const EmbyDeepDeleteView = () => import('./views/EmbyDeepDeleteView.vue')
const EmbyMissingView = () => import('./views/EmbyMissingView.vue')
const EmbyProxyView = () => import('./views/EmbyProxyView.vue')
const EmbyCacheView = () => import('./views/EmbyCacheView.vue')
const EmbyUsersView = () => import('./views/EmbyUsersView.vue')
const PortalSettingsView = () => import('./views/PortalSettingsView.vue')
const RegisterView = () => import('./views/RegisterView.vue')
const LoginView = () => import('./views/LoginView.vue')
const AdminLoginView = () => import('./views/AdminLoginView.vue')
const PersonalPlaybackView = () => import('./views/PersonalPlaybackView.vue')
const MyFollowsView = () => import('./views/MyFollowsView.vue')
const NotificationsView = () => import('./views/NotificationsView.vue')
const FollowManagementView = () => import('./views/FollowManagementView.vue')
const UpdatesView = () => import('./views/UpdatesView.vue')
const GyingView = () => import('./views/GyingView.vue')
const WoniuView = () => import('./views/WoniuView.vue')
const JyingView = () => import('./views/JyingView.vue')
const NanShareView = () => import('./views/NanShareView.vue')
const ResourceConfigView = () => import('./views/ResourceConfigView.vue')
const SubtitleSettingsView = () => import('./views/SubtitleSettingsView.vue')
const AnimeWorkspaceView = () => import('./views/AnimeWorkspaceView.vue')
const AnimeSettingsView = () => import('./views/AnimeSettingsView.vue')

// 使用路径路由，NAS 由 Go 返回前端入口，直接访问和刷新均可恢复页面。
export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', name: 'login', component: LoginView, meta: { public: true } },
    { path: '/admin/login', name: 'admin-login', component: AdminLoginView, meta: { public: true } },
    { path: '/account/playback', name: 'personal-playback', component: PersonalPlaybackView, meta: { defaultSidebarCollapsed: false } },
    { path: '/register', name: 'register', component: RegisterView, meta: { public: true } },
    { path: '/notifications', name: 'notifications', component: NotificationsView, meta: { defaultSidebarCollapsed: true } },
    { path: '/updates', name: 'updates', component: UpdatesView, meta: { defaultSidebarCollapsed: true } },
    { path: '/follows/manage', name: 'follow-management', component: FollowManagementView, meta: { defaultSidebarCollapsed: false } },
    { path: '/anime', name: 'anime-discovery', component: AnimeWorkspaceView, meta: { defaultSidebarCollapsed: false }, beforeEnter: to => {
      const query = animeRememberedQuery()
      // 恢复选番条件，但不覆盖打开工具前的页面。
      if (!Object.keys(to.query).length && query) return { path: '/anime', query }
    } },
    { path: '/anime/new', name: 'anime-subscription-new', component: AnimeWorkspaceView, meta: { managementSection: '/anime', defaultSidebarCollapsed: false, mobileOverlay: true } },
    { path: '/anime/settings', name: 'anime-settings', component: AnimeSettingsView, meta: { managementSection: '/anime', defaultSidebarCollapsed: false } },
    { path: '/anime/subscriptions/:id/edit', name: 'anime-subscription-edit', component: AnimeWorkspaceView, meta: { managementSection: '/anime', defaultSidebarCollapsed: false, mobileOverlay: true } },
    { path: '/anime/subscriptions/:id?', name: 'anime-subscriptions', component: AnimeWorkspaceView, meta: { managementSection: '/anime', defaultSidebarCollapsed: false, mobileOverlay: ({ params }) => !!params.id } },
    { path: '/follows', name: 'my-follows', component: MyFollowsView, meta: { defaultSidebarCollapsed: false } },
    { path: '/users', name: 'users-category', component: HomeView, props: { category: 'users' }, meta: { categoryPage: true, defaultSidebarCollapsed: false } },
    { path: '/users/list', name: 'user-management', component: EmbyUsersView, meta: { defaultSidebarCollapsed: false } },
    { path: '/users/invites', name: 'user-invites', component: PortalSettingsView, meta: { defaultSidebarCollapsed: false } },
    { path: '/settings/naming', redirect: to => ({ name: 'naming-settings', query: to.query, hash: to.hash }) },
    { path: '/settings/classification', redirect: to => ({ name: 'classification-settings', query: to.query, hash: to.hash }) },
    { path: '/media/organize', component: () => import('./views/OrganizeWorkspaceView.vue'), meta: { managementSection: '/media/organize', defaultSidebarCollapsed: false, workspacePanelMotion: true }, children: [
      { path: '', name: 'media-organize', component: () => import('./views/MediaOrganizeView.vue') },
      { path: 'history', name: 'media-organize-history', component: () => import('./views/MediaOrganizeHistoryView.vue') },
      { path: 'naming', name: 'naming-settings', component: () => import('./views/NamingSettingsView.vue') },
      { path: 'classification', name: 'classification-settings', component: () => import('./views/ClassificationSettingsView.vue') },
      { path: 'recognition', name: 'recognition-settings', component: () => import('./views/RecognitionSettingsView.vue') },
      { path: 'quality', name: 'media-quality-settings', component: () => import('./views/MediaQualitySettingsView.vue') },
    ] },
    { path: '/', name: 'home', component: DashboardView, props: { kind: 'tv' }, meta: { defaultSidebarCollapsed: true } },
    { path: '/tv', name: 'tv', component: DashboardView, props: { kind: 'tv' }, meta: { defaultSidebarCollapsed: true } },
    { path: '/movie', name: 'movie', component: DashboardView, props: { kind: 'movie' }, meta: { defaultSidebarCollapsed: true } },
    { path: '/search', name: 'search', component: SearchView, meta: { defaultSidebarCollapsed: true } },
    { path: '/person/:tmdbId', name: 'person', component: PersonView, props: route => ({ tmdbId: String(route.params.tmdbId) }), meta: { defaultSidebarCollapsed: true } },
    { path: '/collection/:tmdbId', name: 'collection', component: CollectionView, props: route => ({ tmdbId: String(route.params.tmdbId) }), meta: { defaultSidebarCollapsed: true } },
    { path: '/tv/:tmdbId', name: 'tv-detail', component: MediaDetailView, props: route => ({ kind: 'tv', tmdbId: String(route.params.tmdbId) }), meta: { defaultSidebarCollapsed: true } },
    { path: '/movie/:tmdbId', name: 'movie-detail', component: MediaDetailView, props: route => ({ kind: 'movie', tmdbId: String(route.params.tmdbId) }), meta: { defaultSidebarCollapsed: true } },
    { path: '/115', name: 'p115-category', component: HomeView, props: { category: 'p115' }, meta: { categoryPage: true, defaultSidebarCollapsed: false } },
    { path: '/115/pool', name: 'p115-pool', redirect: '/helper115#pool' },
    { path: '/helper115', name: 'helper115', component: P115View, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/login', redirect: '/helper115' },
    { path: '/115/share', name: 'share', component: ShareView, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/share/generate', name: 'share-generate', component: ShareView, props: { tab: 'generate' }, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/share/logs', name: 'share-logs', component: ShareView, props: { tab: 'logs' }, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/cloud-download', name: 'cloud-download', component: CloudDownloadView, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/folder-monitor', name: 'folder-monitor', component: FolderMonitorView, meta: { defaultSidebarCollapsed: false } },
    { path: '/115/drive-strm', name: 'drive-strm', component: () => import('./views/DriveSTRMView.vue'), meta: { defaultSidebarCollapsed: false } },
    { path: '/115/ed2k-strm', name: 'ed2k-strm', component: () => import('./views/ED2KSTRMView.vue'), meta: { defaultSidebarCollapsed: false } },
    { path: '/115/ed2k-share', name: 'ed2k-share', component: () => import('./views/ED2KShareView.vue'), meta: { defaultSidebarCollapsed: false } },
    { path: '/115/download-organize', name: 'download-organize', component: DownloadOrganizeView, meta: { defaultSidebarCollapsed: false } },
    { path: '/telegram', component: () => import('./views/TelegramWorkspaceView.vue'), meta: { managementSection: '/telegram', defaultSidebarCollapsed: false, workspacePanelMotion: true }, children: [
      { path: 'user', alias: '', name: 'telegram-user', component: TelegramUserView },
      { path: 'bot', name: 'telegram', component: TelegramView },
      { path: 'relay', name: 'telegram-relay', component: () => import('./views/TelegramRelayView.vue') },
    ] },
    { path: '/telegram/channels', redirect: '/resources/telegram' },
    { path: '/resources/telegram', name: 'telegram-search', component: () => import('./views/TelegramSearchView.vue'), meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/resources', name: 'resource-config', component: ResourceConfigView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/resources/search', name: 'resource-search-settings', component: () => import('./views/SearchSettingsView.vue'), meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/resources/subtitles', name: 'subtitle-settings', component: SubtitleSettingsView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/resources/network', name: 'network-proxy', component: () => import('./views/NetworkProxyView.vue'), meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/resources/clouddrive2', name: 'clouddrive2', component: () => import('./views/CloudDrive2View.vue'), meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/logs', name: 'logs', component: LogsView, meta: { defaultSidebarCollapsed: false } },
    { path: '/gying', name: 'gying', component: GyingView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/woniu', name: 'woniu', component: WoniuView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/jying', name: 'jying', component: JyingView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/nanshare', name: 'nanshare', component: NanShareView, meta: { managementSection: '/resources', defaultSidebarCollapsed: false } },
    { path: '/emby', name: 'emby-category', component: HomeView, props: { category: 'emby' }, meta: { categoryPage: true, defaultSidebarCollapsed: false } },
    { path: '/emby/library', name: 'emby', component: EmbyView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/refresh', name: 'emby-refresh', component: EmbyRefreshView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/deep-delete', name: 'emby-deep-delete', component: EmbyDeepDeleteView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/missing', name: 'emby-missing', component: EmbyMissingView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/proxy', name: 'emby-proxy', component: EmbyProxyView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/cache', name: 'emby-cache', component: EmbyCacheView, meta: { defaultSidebarCollapsed: false } },
    { path: '/emby/users', redirect: '/users/list' },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
  scrollBehavior: (to, from, savedPosition) => {
    if (isDashboardPath(to.path)) return to.fullPath === from.fullPath ? false : dashboardScrollPosition(to.fullPath, savedPosition)
    // The missing view restores its per-view/page scroll after installing cached rows.
    if (to.name === 'emby-missing') return false
    // Anime installs cached rows before restoring each filter/page's scroll.
    if (to.path === '/anime' || to.path.startsWith('/anime/')) return false
    // Changing only the selected date should not jump the update grid back to the top.
    if (to.name === 'updates' && from.name === 'updates') return false
    if (savedPosition) return savedPosition
    return { top: 0 }
  },
})

// 兼容旧看板搜索地址，搜索统一进入独立页面。
router.beforeEach(async (to, from) => {
  if (to.meta.public) { prepareDashboardNavigation(); return }
  // Calendar filters stay local. Periodic verification and API authorization
  // still apply; entering another page continues to verify the session.
  const localCatalogNavigation = to.name === 'anime-discovery' && from.name === to.name && portalUser.value?.role === 'admin' && !portalAuthError.value
  const user = localCatalogNavigation ? portalUser.value : await ensurePortalSession()
  const browsing = portalBrowseRoutes.has(String(to.name))
  if (!portalToken.value) return { path: browsing ? '/login' : '/admin/login', query: to.fullPath === '/' ? {} : { redirect: to.fullPath }, replace: true }
  // Keep the verified page when an awaited background probe failed quietly.
  // Initial/hard failures must finish routing so App can mount its recovery UI.
  if (!user && portalUser.value && !portalAuthError.value) return false
  if (user && user.role !== 'admin' && !browsing) return { path: '/', replace: true }
  if (['/', '/movie', '/tv'].includes(to.path) && typeof to.query.q === 'string' && to.query.q.trim()) {
    return { path: '/search', query: { q: to.query.q.trim(), scope: to.path === '/movie' ? 'movie' : 'tv' }, replace: true }
  }
  if (to.path === '/') {
    const target = router.resolve(rememberedDashboardHome.value)
    return { path: target.path, query: Object.keys(to.query).length ? to.query : target.query, hash: to.hash, replace: true }
  }
  prepareDashboardNavigation(isDashboardPath(to.path) ? to.fullPath : undefined)
})

// 只允许返回已知的站内业务页面，登录、注册及外部地址不能作为跳转目标。
export function loginReturnPath(value: unknown) {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') || value.includes('\\')) return '/'
  const target = router.resolve(value)
  if (!target.name || target.meta.public || target.matched.some(record => record.redirect)) return '/'
  return target.fullPath
}
