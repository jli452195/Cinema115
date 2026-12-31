import type { JyingAvailableSpecBadge, JyingResource } from '../types/jying'
import { normalize115Share } from './shareLink'

// 聚影资源展示与筛选纯工具函数，不依赖 Vue 响应式状态。

export const jyingResourceTypeOrder = [
  '115',
  'magnet',
  'ed2k',
  'quark',
  'baidu',
  'aliyun',
  'guangya',
  'xunlei',
  '123',
  'uc',
  'tianyi',
  'mobile',
  'other',
] as const

const resolutionLabels: Record<string, string> = {
  '8k': '8K',
  '4k': '4K',
  '2k': '2K',
  '1080p': '1080P',
  '720p': '720P',
  '480p': '480P',
}

const hdrLabels: Record<string, string> = {
  dolby_vision: '杜比视界',
  hdr_vivid: 'HDR Vivid',
  hdr10_plus: 'HDR10+',
  hdr10: 'HDR10',
  hdr: 'HDR',
  sdr: 'SDR',
}

const audioLabels: Record<string, string> = {
  atmos: '杜比全景声',
  truehd: 'TrueHD',
  dts_hd: 'DTS-HD',
  ddp: '杜比音效',
  dts: 'DTS',
  aac: 'AAC',
  flac: 'FLAC',
  lpcm: 'LPCM',
}

const sourceLabels: Record<string, string> = {
  bluray_iso: '蓝光原盘',
  bluray_remux: 'REMUX',
  bdrip: '蓝光压制',
  web_dl: 'WEB-DL',
  hdtv: 'HDTV',
  dvd: 'DVD',
  cam: '枪版',
}

const codecLabels: Record<string, string> = {
  h265: 'H.265',
  h264: 'H.264',
  av1: 'AV1',
  vp9: 'VP9',
}

const subtitleLabels: Record<string, string> = {
  zh_cn_en: '简英双语',
  zh_cn_ja: '简日双语',
  zh_tw_ja: '繁日双语',
  zh_cn: '简中',
  zh_tw: '繁中',
  raw: '生肉',
  internal: '内封',
  external: '外挂',
  embedded: '内嵌',
}

const packageKindLabels: Record<string, string> = {
  movie_file: '电影',
  multi_season: '多季合集',
  season_pack: '整季合集',
  episode_pack: '多集包',
  single_episode: '单集',
  audio: '音频',
  insufficient: '未分类',
}

export interface JyingTypeTabOption {
  value: string
  label: string
  count: number
}

export interface JyingResourceMetric {
  label: string
  value: string
  tabular?: boolean
}

export function jyingTypeRank(type: string): number {
  const index = jyingResourceTypeOrder.indexOf(type as typeof jyingResourceTypeOrder[number])
  return index < 0 ? jyingResourceTypeOrder.length : index
}

export function buildJyingTypeOptions(resources: readonly JyingResource[]): JyingTypeTabOption[] {
  const map = new Map<string, JyingTypeTabOption>()
  for (const item of resources) {
    const existing = map.get(item.type)
    if (existing) existing.count++
    else map.set(item.type, { value: item.type, label: item.typeLabel || item.type, count: 1 })
  }
  const sorted = [...map.values()].sort(
    (a, b) => jyingTypeRank(a.value) - jyingTypeRank(b.value) || a.label.localeCompare(b.label, 'zh-CN'),
  )
  return [{ value: 'all', label: '全部', count: resources.length }, ...sorted]
}

const qualitySpecCategories = new Set(['resolution', 'hdr', 'audio', 'source', 'codec', 'subtitle', 'edition'])

export function buildJyingSpecOptions(
  resources: readonly JyingResource[],
  fallback?: readonly JyingAvailableSpecBadge[],
): JyingAvailableSpecBadge[] {
  // 只保留画质/HDR/音轨/片源/编码/字幕/版本等规格脚标，过滤大小和零散季集编号以防筛选栏膨胀。
  const counts = new Map<string, JyingAvailableSpecBadge>()
  for (const item of resources) {
    for (const badge of item.specBadgeItems || []) {
      if (!badge.code || !qualitySpecCategories.has(badge.category)) continue
      const current = counts.get(badge.code)
      if (current) current.count++
      else counts.set(badge.code, { ...badge, count: 1 })
    }
  }
  if (counts.size > 0) {
    return [...counts.values()].sort((a, b) => b.count - a.count || a.label.localeCompare(b.label, 'zh-CN'))
  }
  return (fallback || []).filter(item => qualitySpecCategories.has(item.category))
}

export function buildJyingPackageOptions(resources: readonly JyingResource[]): JyingTypeTabOption[] {
  const counts = new Map<string, JyingTypeTabOption>()
  for (const item of resources) {
    const kind = item.packageKind?.trim()
    if (!kind || kind === 'movie_file') continue
    const existing = counts.get(kind)
    if (existing) existing.count++
    else counts.set(kind, { value: kind, label: item.packageKindLabel || packageKindLabels[kind] || kind, count: 1 })
  }
  if (counts.size <= 1) return []
  const order = ['multi_season', 'season_pack', 'episode_pack', 'single_episode', 'audio', 'insufficient']
  const sorted = [...counts.values()].sort((a, b) => {
    const rankA = order.indexOf(a.value)
    const rankB = order.indexOf(b.value)
    return (rankA < 0 ? order.length : rankA) - (rankB < 0 ? order.length : rankB)
  })
  return [{ value: 'all', label: '全部分包', count: resources.length }, ...sorted]
}

export function jyingResourceMatchesSpecs(item: JyingResource, selectedCodes: readonly string[]): boolean {
  if (!selectedCodes.length) return true
  const codes = new Set((item.specBadgeItems || []).map(badge => badge.code))
  return selectedCodes.every(code => codes.has(code))
}

export function jyingResourceTitle(item: JyingResource): string {
  const parts: string[] = []
  const resolution = item.resolutionLabel || resolutionLabels[(item.specs?.resolution || item.resolution || '').toLowerCase()]
  if (resolution) parts.push(resolution)
  const hdr = item.specs?.hdr ? hdrLabels[item.specs.hdr] || item.specs.hdr : ''
  if (hdr && hdr !== 'SDR') parts.push(hdr)
  const source = item.specs?.source ? sourceLabels[item.specs.source] || item.specs.source : ''
  if (source) parts.push(source)
  const span = jyingEpisodeSummary(item)
  if (span) parts.push(span)
  if (parts.length > 0) return parts.join(' · ')
  if (item.specBadges?.length) return item.specBadges.slice(0, 3).join(' · ')
  return `${item.typeLabel || '网盘'}资源`
}

export function jyingEpisodeSummary(item: JyingResource): string {
  const parts: string[] = []
  const pkg = item.packageKind && item.packageKind !== 'movie_file'
    ? (item.packageKindLabel || packageKindLabels[item.packageKind] || '')
    : ''
  if (pkg) parts.push(pkg)
  if (item.specs?.seasonSpan) parts.push(item.specs.seasonSpan)
  if (item.specs?.episodeRange) parts.push(item.specs.episodeRange)
  return parts.join(' ')
}

export function jyingResourceMetrics(item: JyingResource): JyingResourceMetric[] {
  const metrics: JyingResourceMetric[] = []
  const specs = item.specs || {}
  const resolution = item.resolutionLabel || resolutionLabels[(specs.resolution || item.resolution || '').toLowerCase()] || ''
  const hdr = specs.hdr ? hdrLabels[specs.hdr] || specs.hdr : ''
  const videoParts = [resolution, hdr, specs.codec ? codecLabels[specs.codec] || specs.codec : ''].filter(Boolean)
  if (videoParts.length) {
    metrics.push({ label: '画质', value: videoParts.join(' / ') })
  }
  const size = specs.fileSize || item.size || ''
  if (size) {
    metrics.push({ label: '大小', value: size, tabular: true })
  }
  const source = specs.source ? sourceLabels[specs.source] || specs.source : ''
  const audio = (specs.audio || []).map(code => audioLabels[code] || code).filter(Boolean)
  const mediaParts = [source, ...audio].filter(Boolean)
  if (mediaParts.length) {
    metrics.push({ label: '规格', value: mediaParts.join(' / ') })
  }
  const subParts = [
    specs.subtitleLanguage ? subtitleLabels[specs.subtitleLanguage] || specs.subtitleLanguage : '',
    specs.subtitleType ? subtitleLabels[specs.subtitleType] || specs.subtitleType : '',
  ].filter(Boolean)
  if (subParts.length) {
    metrics.push({ label: '字幕', value: subParts.join(' / ') })
  }
  const episode = jyingEpisodeSummary(item)
  if (episode) {
    metrics.push({ label: '范围', value: episode })
  }
  return metrics
}

export function jyingResourceSearchText(item: JyingResource): string {
  return [
    item.typeLabel,
    item.type,
    jyingResourceTitle(item),
    item.packageKindLabel,
    item.size,
    item.specs?.fileSize,
    item.specs?.seasonSpan,
    item.specs?.episodeRange,
    ...(item.specBadges || []),
  ].filter(Boolean).join(' ').toLowerCase()
}

export function canJyingShare115(item: JyingResource): boolean {
  return item.linkExposed && item.type === '115' && normalize115Share(item.url) !== ''
}

export function canJyingCloudDownload(item: JyingResource): boolean {
  return item.linkExposed && (item.category === 'magnet' || item.category === 'ed2k') && Boolean(item.url)
}

export function formatJyingCopyPayload(item: JyingResource): string {
  if (!item.password?.trim()) return item.url
  return `${item.url}\n提取码：${item.password.trim()}`
}

export function jyingMatchedByLabel(method: string): string {
  switch (method) {
    case 'tmdb':
      return 'TMDB 精确匹配'
    case 'imdb':
      return 'IMDb 匹配'
    case 'title':
      return '片名匹配'
    case 'original':
      return '原名匹配'
    default:
      return ''
  }
}
