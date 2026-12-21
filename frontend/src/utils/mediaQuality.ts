import type {
  MediaQualityCandidateResult,
  MediaQualityComparisonKind,
  MediaQualityDynamicRange,
  MediaQualityGroupDefinition,
  MediaQualityPolicy,
  MediaQualityPreserveTrait,
  MediaQualityPreviewCandidateInput,
  MediaQualityPreviewResponse,
  MediaQualityPreviewWorkInput,
  MediaQualityRetentionMatch,
  MediaQualityRetentionMode,
  MediaQualityRetentionPolicy,
  MediaQualityRetentionRule,
  MediaQualityShareCandidateDraft,
  MediaQualitySlotId,
  MediaQualitySlotResult,
  MediaQualityValidationIssue,
  MediaQualityWorkKind,
  Share115FileItem,
} from '../types/mediaQuality'

export const MEDIA_QUALITY_SLOT_ORDER: readonly MediaQualitySlotId[] = ['dv', 'hdr', 'sdr']
export const MEDIA_QUALITY_WEIGHT_MIN = 0
export const MEDIA_QUALITY_WEIGHT_MAX = 10
export const MEDIA_QUALITY_POINTS_MIN = -100
export const MEDIA_QUALITY_POINTS_MAX = 100
export const MEDIA_QUALITY_SLOT_CAPACITY_MIN = 1
export const MEDIA_QUALITY_SLOT_CAPACITY_MAX = 5
export const MEDIA_QUALITY_MAX_CANDIDATES = 40
export const MEDIA_QUALITY_MAX_NAME_BYTES = 1024
export const MEDIA_QUALITY_MAX_ED2K_BYTES = 4096
export const MEDIA_QUALITY_TMDB_ID_MAX = 2147483647
export const MEDIA_QUALITY_SEASON_MAX = 1000
export const MEDIA_QUALITY_EPISODE_MAX = 10000

export const MEDIA_QUALITY_SLOT_META: Record<MediaQualitySlotId, { label: string; subtitle: string }> = {
  dv: { label: 'DV', subtitle: '杜比视界' },
  hdr: { label: 'HDR', subtitle: '高动态范围' },
  sdr: { label: 'SDR', subtitle: '标准动态范围' },
}

export const MEDIA_QUALITY_PRESERVE_OPTIONS: readonly { value: MediaQualityPreserveTrait; label: string }[] = [
  { value: 'mandarin', label: '已有国语' },
  { value: 'zh', label: '已有中文字幕' },
  { value: 'zh-styled-ass', label: '已有中文特效字幕' },
]

const DEFAULT_SAMPLE_PREVIEW_CANDIDATES = [
  'Dune.Part.Two.2024.2160p.UHD.BluRay.REMUX.DV.HDR10.HEVC.TrueHD.7.1.Atmos-GroupA.mkv',
  'Dune.Part.Two.2024.2160p.WEB-DL.HDR10.H.265.10bit.DDP5.1.Atmos-GroupB.mkv',
  'Dune.Part.Two.2024.1080p.BluRay.SDR.x264.8bit.DTS-HD.MA.5.1.CHS-GroupC.mkv',
  'Dune.Part.Two.2024.1080p.WEB-DL.AAC2.0.H.264-GroupD.mkv',
  'Dune.Part.Two.2024.2160p.WEB-DL.H.265.DDP5.1-GroupE.mkv',
].join('\n')

/**
 * 填入内置 Dune 示例时的输入预设：明确按“同部电影”试算，若已开启 Emby 对比则暂关开关但保留原作品字段。
 */
export function applySamplePreviewPreset(workDraft: PreviewWorkDraft): {
  candidatesText: string
  comparisonKind: MediaQualityComparisonKind
} {
  workDraft.enabled = false
  return {
    candidatesText: DEFAULT_SAMPLE_PREVIEW_CANDIDATES,
    comparisonKind: 'movie',
  }
}

export const RETENTION_MATCH_KEYS: readonly (keyof MediaQualityRetentionMatch)[] = [
  'dynamicRanges',
  'resolutions',
  'sources',
  'videoCodecs',
  'audio',
  'subtitles',
]

const RETENTION_MATCH_KEY_TO_GROUP: Partial<Record<keyof MediaQualityRetentionMatch, string>> = {
  resolutions: 'resolution',
  sources: 'source',
  videoCodecs: 'videoCodec',
  audio: 'audio',
  subtitles: 'subtitles',
}

export const RETENTION_MATCH_LABELS: Record<keyof MediaQualityRetentionMatch, string> = {
  dynamicRanges: '动态范围',
  resolutions: '分辨率',
  sources: '片源',
  videoCodecs: '视频编码',
  audio: '音轨',
  subtitles: '字幕',
}

const FALLBACK_FIELD_LABELS: Record<string, string> = {
  resolution: '分辨率',
  source: '片源',
  videoCodec: '视频编码',
  bitDepth: '位深',
  audio: '音轨',
  subtitles: '字幕',
  fileSize: '文件大小',
  videoBitrate: '视频码率',
  dynamicRange: '动态范围',
  dynamic_range: '动态范围',
  hdr: '动态范围（HDR）',
  dv: '杜比视界（DV）',
  sdr: '标准动态范围（SDR）',
  slot: '动态范围分槽',
  colorSpace: '色彩空间',
  frameRate: '帧率',
}

const EVIDENCE_SOURCE_LABELS: Record<string, string> = {
  title: '原名',
  filename: '原名',
  name: '原名',
  raw: '原名',
  release: '原名',
  parsed: '原名',
  ed2k: 'ED2K',
  share115: '115 分享',
  manual: '手工',
  emby: 'Emby',
  emby_filename: 'Emby 文件名',
  emby_name: 'Emby 显示名',
  library: 'Emby',
  mediainfo: 'Emby',
  media_info: 'Emby',
  probe: 'Emby',
  inferred: '推定',
  assumed: '推定',
  default: '推定',
  fallback: '推定',
  conflict: '冲突',
}

const SLOT_STATE_LABELS: Record<string, string> = {
  known: '已明确分槽',
  confirmed: '已确认分槽',
  explicit: '显式标记',
  matched: '已匹配分槽',
  inferred: '推定分槽（待确认）',
  inferred_sdr: '推定 SDR（待确认）',
  unclassified: '暂无法自动分槽',
  unknown: '当前证据不足',
  conflict: '动态范围标记冲突',
}

const RETENTION_SLOT_STATUS_LABELS: Record<string, { label: string; tone: 'selected' | 'muted' | 'disabled' | 'skipped' | 'warning' }> = {
  selected: { label: '已选中', tone: 'selected' },
  empty: { label: '未命中', tone: 'muted' },
  disabled: { label: '已停用', tone: 'disabled' },
  skipped: { label: '后续未检查', tone: 'skipped' },
  unavailable: { label: '暂未评估', tone: 'warning' },
}

const CANDIDATE_RETENTION_STATUS_LABELS: Record<string, { label: string; tone: 'selected' | 'fallback' | 'protected' | 'excluded' | 'pending' | 'muted' }> = {
  selected: { label: '已入选', tone: 'selected' },
  fallback: { label: '兜底保留', tone: 'fallback' },
  protected: { label: '必保拦截', tone: 'protected' },
  excluded: { label: '已排除', tone: 'excluded' },
  pending: { label: '待确认', tone: 'pending' },
  'not-selected': { label: '未入选', tone: 'muted' },
}

const FALLBACK_STATUS_LABELS: Record<string, string> = {
  selected: '已触发兜底保留',
  applied: '已触发兜底保留',
  empty: '兜底未命中可用版本',
  disabled: '未启用兜底保留',
  skipped: '正式规则已命中，未进入兜底',
  unavailable: '条件不足，暂未评估兜底',
}

const DYNAMIC_RANGE_CONFLICT_KEYS = new Set(['dynamicrange', 'dynamic_range', 'slot', 'hdr', 'dv', 'sdr'])

// 与后端 DefaultVideoExtensions 对齐的视频扩展名白名单，用于 115 分享只读选文件时排除字幕、.strm、.bdmv 索引等非视频项。
const VIDEO_FILE_EXTENSIONS = new Set([
  'mp4', 'mkv', 'ts', 'iso', 'rmvb', 'avi', 'mov', 'mpeg', 'mpg', 'wmv', '3gp', 'asf', 'm4v', 'm2ts', 'webm',
])

const utf8Encoder = new TextEncoder()

export function utf8ByteLength(value: string): number {
  return utf8Encoder.encode(value).length
}

/**
 * 判断单行是否为完整 ED2K 链接，仅用于字节上限校验与界面提示，不改写原链接。
 */
export function isEd2kCandidateLine(value: string): boolean {
  return /^ed2k:\/\/\|file\|/i.test(value.trim())
}

/**
 * 计算 115 分享下一页 offset：始终基于响应 offset + 实际返回条数；空页时返回 undefined 防止死循环。
 */
export function getShare115NextOffset(offset: number, pageLength: number, totalCount: number): number | undefined {
  if (!Number.isInteger(offset) || offset < 0) return undefined
  if (!Number.isInteger(pageLength) || pageLength <= 0) return undefined
  if (!Number.isInteger(totalCount) || totalCount <= 0) return undefined
  const next = offset + pageLength
  return next < totalCount ? next : undefined
}

export function isVideoFileName(name: string): boolean {
  const trimmed = name.trim()
  const dot = trimmed.lastIndexOf('.')
  if (dot <= 0 || dot === trimmed.length - 1) return false
  return VIDEO_FILE_EXTENSIONS.has(trimmed.slice(dot + 1).toLowerCase())
}

export function isPositiveDecimalIntegerString(value: unknown): value is string {
  return typeof value === 'string' && /^[1-9]\d*$/.test(value.trim())
}

/**
 * 将 115 分享接口返回的单个文件转为预览候选草稿。
 * 仅接受正数且为 JS 安全整数的大小；否则作为大小未知，不附带 sizeBytes/sizeSource。
 */
export function buildShare115CandidateDraft(file: Share115FileItem): MediaQualityShareCandidateDraft | undefined {
  if (file.directory) return undefined
  const name = file.name.trim()
  if (!name || !isVideoFileName(name)) return undefined
  const hasValidSize = typeof file.size === 'number' && Number.isSafeInteger(file.size) && file.size > 0
  const key = `${file.id || name}:${file.sha1 || ''}:${hasValidSize ? String(file.size) : 'unknown'}`
  return hasValidSize
    ? { key, name, sizeBytes: String(file.size), sizeSource: 'share115' }
    : { key, name }
}

/**
 * 使用 BigInt 精确格式化十进制字节串，避免超过 Number.MAX_SAFE_INTEGER 时损失精度。
 */
export function formatDecimalBytes(decimalBytes?: string): string {
  if (!isPositiveDecimalIntegerString(decimalBytes)) return ''
  const raw = BigInt(decimalBytes.trim())
  const units = [
    { suffix: 'TiB', factor: 1099511627776n },
    { suffix: 'GiB', factor: 1073741824n },
    { suffix: 'MiB', factor: 1048576n },
    { suffix: 'KiB', factor: 1024n },
  ]
  for (const unit of units) {
    if (raw >= unit.factor) {
      return `${formatScaledBigInt(raw, unit.factor, 2)} ${unit.suffix}`
    }
  }
  return `${raw.toString()} B`
}

/**
 * 使用 BigInt 精确格式化十进制码率（bps），输出 Mbps / kbps / bps。
 */
export function formatDecimalBitrate(decimalBps?: string): string {
  if (!isPositiveDecimalIntegerString(decimalBps)) return ''
  const raw = BigInt(decimalBps.trim())
  if (raw >= 1000000n) {
    return `${formatScaledBigInt(raw, 1000000n, 2)} Mbps`
  }
  if (raw >= 1000n) {
    return `${formatScaledBigInt(raw, 1000n, 1)} kbps`
  }
  return `${raw.toString()} bps`
}

function formatScaledBigInt(value: bigint, divisor: bigint, decimals: number): string {
  const scale = 10n ** BigInt(decimals)
  // 四舍五入到指定小数位，全程使用 BigInt 运算。
  const scaled = (value * scale * 2n + divisor) / (divisor * 2n)
  const whole = scaled / scale
  const frac = (scaled % scale).toString().padStart(decimals, '0').replace(/0+$/, '')
  return frac ? `${whole.toString()}.${frac}` : whole.toString()
}

export function formatDurationSeconds(seconds?: number): string {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds) || seconds <= 0) return ''
  const total = Math.round(seconds)
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  if (hours > 0) return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`
  if (minutes > 0) return secs > 0 ? `${minutes}m ${secs}s` : `${minutes}m`
  return `${secs}s`
}

function cloneRetentionMatch(match?: MediaQualityRetentionMatch): MediaQualityRetentionMatch {
  const next: MediaQualityRetentionMatch = {}
  for (const key of RETENTION_MATCH_KEYS) {
    const values = match?.[key]
    if (Array.isArray(values) && values.length > 0) {
      next[key] = [...new Set(values.map(item => String(item).trim()).filter(Boolean))]
    }
  }
  return next
}

function cloneRetentionRule(rule: MediaQualityRetentionRule, mode: MediaQualityRetentionMode): MediaQualityRetentionRule {
  return {
    id: rule.id,
    label: rule.label,
    enabled: Boolean(rule.enabled),
    capacity: mode === 'priority' ? 1 : rule.capacity,
    match: cloneRetentionMatch(rule.match),
  }
}

export function cloneRetentionPolicy(retention: MediaQualityRetentionPolicy): MediaQualityRetentionPolicy {
  const next: MediaQualityRetentionPolicy = {
    mode: retention.mode === 'slots' ? 'slots' : 'priority',
    priorities: (retention.priorities ?? []).map(rule => cloneRetentionRule(rule, 'priority')),
    slots: (retention.slots ?? []).map(rule => cloneRetentionRule(rule, 'slots')),
    fallbackEnabled: Boolean(retention.fallbackEnabled),
  }
  if (retention.allowedRanges?.length) {
    next.allowedRanges = [...new Set(retention.allowedRanges)]
  }
  if (retention.minResolution?.trim()) {
    next.minResolution = retention.minResolution.trim()
  }
  if (retention.preserve?.length) {
    next.preserve = [...new Set(retention.preserve)]
  }
  return next
}

/**
 * 依据旧三槽配置构建默认保留策略草稿，便于兼容未返回 retention 字段的旧配置。
 */
export function buildDefaultRetentionFromSlots(
  slots: readonly { id: MediaQualitySlotId; capacity: number }[],
): MediaQualityRetentionPolicy {
  const capacityMap = new Map(slots.map(slot => [slot.id, slot.capacity]))
  const slotRules: MediaQualityRetentionRule[] = MEDIA_QUALITY_SLOT_ORDER.map(id => ({
    id,
    label: MEDIA_QUALITY_SLOT_META[id].label,
    enabled: true,
    capacity: capacityMap.get(id) ?? 1,
    match: { dynamicRanges: [id] },
  }))
  const priorityRules: MediaQualityRetentionRule[] = MEDIA_QUALITY_SLOT_ORDER.map(id => ({
    id,
    label: MEDIA_QUALITY_SLOT_META[id].label,
    enabled: true,
    capacity: 1,
    match: { dynamicRanges: [id] },
  }))
  return {
    mode: 'slots',
    priorities: priorityRules,
    slots: slotRules,
    fallbackEnabled: false,
  }
}

export function countRetentionMatchConditions(match?: MediaQualityRetentionMatch): number {
  if (!match) return 0
  let total = 0
  for (const key of RETENTION_MATCH_KEYS) {
    const list = match[key]
    if (Array.isArray(list)) total += list.filter(Boolean).length
  }
  return total
}

export function createRetentionRule(
  mode: MediaQualityRetentionMode,
  existingIds: readonly string[],
): MediaQualityRetentionRule {
  const used = new Set(existingIds.map(id => id.trim().toLowerCase()))
  used.add('fallback')
  let seq = existingIds.length + 1
  while (used.has(`rule-${seq}`)) seq++
  return {
    id: `rule-${seq}`,
    label: `${mode === 'priority' ? '顺位规则' : '槽位规则'} ${seq}`,
    enabled: true,
    capacity: 1,
    match: {},
  }
}

export function getRetentionMatchOptions(
  key: keyof MediaQualityRetentionMatch,
  catalog: readonly MediaQualityGroupDefinition[],
): { id: string; label: string }[] {
  if (key === 'dynamicRanges') {
    return MEDIA_QUALITY_SLOT_ORDER.map(id => ({
      id,
      label: `${MEDIA_QUALITY_SLOT_META[id].label}（${MEDIA_QUALITY_SLOT_META[id].subtitle}）`,
    }))
  }
  const groupId = RETENTION_MATCH_KEY_TO_GROUP[key]
  const group = catalog.find(entry => entry.id === groupId)
  const items = (group?.items ?? []).map(item => ({ id: item.id, label: item.label }))
  if (key === 'subtitles' && !items.some(item => item.id === 'zh')) {
    return [{ id: 'zh', label: '任意中字（zh）' }, ...items]
  }
  return items
}

export function formatRetentionRuleSummary(
  rule: MediaQualityRetentionRule,
  catalog: readonly MediaQualityGroupDefinition[],
): string {
  const parts: string[] = []
  for (const key of RETENTION_MATCH_KEYS) {
    const values = rule.match?.[key]
    if (!values?.length) continue
    const optionMap = new Map(getRetentionMatchOptions(key, catalog).map(item => [item.id, item.label]))
    const labels = values.map(id => {
      if (key === 'dynamicRanges') return MEDIA_QUALITY_SLOT_META[id as MediaQualitySlotId]?.label ?? id
      return optionMap.get(id) ?? id
    })
    parts.push(`${RETENTION_MATCH_LABELS[key]}：${labels.join(' / ')}`)
  }
  return parts.length ? parts.join(' · ') : '未选择规格条件'
}

export function cloneMediaQualityPolicy(policy: MediaQualityPolicy): MediaQualityPolicy {
  const cloned: MediaQualityPolicy = {
    groups: policy.groups.map(group => ({
      id: group.id,
      weight: group.weight,
      items: group.items.map(item => ({ id: item.id, points: item.points })),
    })),
    slots: policy.slots.map(slot => ({ id: slot.id, capacity: slot.capacity })),
  }
  if (policy.retention) {
    cloned.retention = cloneRetentionPolicy(policy.retention)
  }
  return cloned
}

/**
 * 依据服务端 catalog 的完整顺序规范化策略，确保提交包含全部组、档位、旧三槽兼容字段与保留策略。
 */
export function normalizePolicyForCatalog(
  policy: MediaQualityPolicy | undefined,
  catalog: readonly MediaQualityGroupDefinition[],
): MediaQualityPolicy {
  const groupMap = new Map((policy?.groups ?? []).map(group => [group.id, group]))
  const slotMap = new Map((policy?.slots ?? []).map(slot => [slot.id, slot]))

  const groups = catalog.map(definition => {
    const existingGroup = groupMap.get(definition.id)
    const itemMap = new Map((existingGroup?.items ?? []).map(item => [item.id, item]))
    return {
      id: definition.id,
      weight: typeof existingGroup?.weight === 'number' ? existingGroup.weight : 0,
      items: definition.items.map(itemDef => {
        const existingItem = itemMap.get(itemDef.id)
        return {
          id: itemDef.id,
          points: typeof existingItem?.points === 'number' ? existingItem.points : 0,
        }
      }),
    }
  })

  const slots = MEDIA_QUALITY_SLOT_ORDER.map(id => {
    const existingSlot = slotMap.get(id)
    return {
      id,
      capacity: typeof existingSlot?.capacity === 'number' ? existingSlot.capacity : 1,
    }
  })

  const normalized: MediaQualityPolicy = { groups, slots }
  if (policy?.retention) {
    normalized.retention = cloneRetentionPolicy(policy.retention)
  }
  return normalized
}

export type ScoringPreset = 'quality' | 'balanced' | 'chinese'

const presetWeights: Record<ScoringPreset, Record<string, number>> = {
  quality: {},
  balanced: { resolution: 5, source: 3, videoCodec: 3, bitDepth: 1, audio: 2, subtitles: 3, fileSize: 0, videoBitrate: 1 },
  chinese: { resolution: 4, source: 3, videoCodec: 2, bitDepth: 0, audio: 6, subtitles: 6, fileSize: 1, videoBitrate: 1 },
}

// 只覆盖目录中已有的权重和档位，新维度和未指定的分值跟随服务端默认值。
export function buildScoringPresets(defaults: MediaQualityPolicy, catalog: readonly MediaQualityGroupDefinition[]) {
  const groups = normalizePolicyForCatalog(defaults, catalog).groups
  function build(preset: ScoringPreset, points: Record<string, Record<string, number>>) {
    return groups.map(group => ({
      id: group.id,
      weight: presetWeights[preset][group.id] ?? group.weight,
      items: group.items.map(item => ({ id: item.id, points: points[group.id]?.[item.id] ?? item.points })),
    }))
  }
  return {
    quality: groups,
    balanced: build('balanced', { resolution: { '2160p': 10, '1080p': 9 }, source: { webdl: 9 } }),
    chinese: build('chinese', { audio: { mandarin: 10 } }),
  }
}

type ScoringPresets = ReturnType<typeof buildScoringPresets>

export function applyScoringPreset(policy: MediaQualityPolicy, presets: ScoringPresets, preset: ScoringPreset) {
  const groups = presets[preset].map(group => ({ ...group, items: group.items.map(item => ({ ...item })) }))
  return { ...policy, groups }
}

export function identifyScoringPreset(policy: MediaQualityPolicy, presets: ScoringPresets): ScoringPreset | 'custom' {
  const groups = new Map(policy.groups.map(group => [group.id, group]))
  for (const name of ['quality', 'balanced', 'chinese'] as const) {
    if (presets[name].length === policy.groups.length && presets[name].every(group => {
      const actual = groups.get(group.id)
      return actual?.weight === group.weight && actual.items.length === group.items.length
        && group.items.every(item => actual.items.find(entry => entry.id === item.id)?.points === item.points)
    })) return name
  }
  return 'custom'
}

export function scoringFocus(policy: MediaQualityPolicy, catalog: readonly MediaQualityGroupDefinition[]) {
  const weights = new Map(policy.groups.map(group => [group.id, group.weight]))
  const top = catalog.map(group => ({ label: group.label, weight: weights.get(group.id) ?? 0 }))
    .filter(group => group.weight > 0)
    .sort((a, b) => b.weight - a.weight)
    .slice(0, 2)
  return top.length ? '当前侧重：' + top.map(group => group.label).join(' · ') : '当前所有维度均未计分'
}

function retentionSignaturePayload(retention?: MediaQualityRetentionPolicy) {
  if (!retention) return null
  const serializeRules = (rules: readonly MediaQualityRetentionRule[]) =>
    rules.map(rule => [
      rule.id,
      rule.label,
      rule.enabled,
      rule.capacity,
      RETENTION_MATCH_KEYS.map(key => rule.match?.[key] ?? []),
    ])
  return {
    mode: retention.mode,
    priorities: serializeRules(retention.priorities ?? []),
    slots: serializeRules(retention.slots ?? []),
    fallbackEnabled: Boolean(retention.fallbackEnabled),
    allowedRanges: retention.allowedRanges ?? [],
    minResolution: retention.minResolution ?? '',
    preserve: retention.preserve ?? [],
  }
}

export function mediaQualityPolicySignature(policy: MediaQualityPolicy): string {
  const payload: Record<string, unknown> = {
    groups: policy.groups.map(group => [
      group.id,
      group.weight,
      group.items.map(item => [item.id, item.points]),
    ]),
    slots: policy.slots.map(slot => [slot.id, slot.capacity]),
  }
  if (policy.retention) {
    payload.retention = retentionSignaturePayload(policy.retention)
  }
  return JSON.stringify(payload)
}

export function mediaQualityPreviewInputSignature(
  policy: MediaQualityPolicy,
  candidates: readonly MediaQualityPreviewCandidateInput[],
  work?: MediaQualityPreviewWorkInput,
  comparisonKind?: MediaQualityComparisonKind,
): string {
  return JSON.stringify({
    policy: mediaQualityPolicySignature(policy),
    candidates: candidates.map(item => [
      item.name,
      item.sizeBytes ?? '',
      item.sizeSource ?? '',
      item.durationSeconds ?? null,
    ]),
    comparisonKind: comparisonKind || null,
    work: work ?? null,
  })
}

export function expandedItemScore(weight: number, points: number): number {
  if (!Number.isFinite(weight) || !Number.isFinite(points)) return 0
  const product = weight * points
  return product === 0 ? 0 : product
}

export function formatSignedScore(score: number): string {
  if (!Number.isFinite(score) || score === 0) return '0'
  return score > 0 ? `+${score}` : `${score}`
}

export function isIntegerInRange(value: unknown, min: number, max: number): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max
}

export function validateMediaQualityPolicy(
  policy: MediaQualityPolicy,
  catalog: readonly MediaQualityGroupDefinition[],
): MediaQualityValidationIssue[] {
  const issues: MediaQualityValidationIssue[] = []
  const groupLabelMap = new Map(catalog.map(group => [group.id, group.label]))
  const itemLabelMap = new Map(
    catalog.map(group => [group.id, new Map(group.items.map(item => [item.id, item.label]))]),
  )

  for (const slot of policy.slots) {
    if (!isIntegerInRange(slot.capacity, MEDIA_QUALITY_SLOT_CAPACITY_MIN, MEDIA_QUALITY_SLOT_CAPACITY_MAX)) {
      const slotLabel = MEDIA_QUALITY_SLOT_META[slot.id]?.label ?? slot.id
      issues.push({
        scope: 'slot',
        slotId: slot.id,
        message: `${slotLabel} 槽保留数量需为 ${MEDIA_QUALITY_SLOT_CAPACITY_MIN}–${MEDIA_QUALITY_SLOT_CAPACITY_MAX} 的整数`,
      })
    }
  }

  for (const group of policy.groups) {
    const groupLabel = groupLabelMap.get(group.id) ?? resolveUnknownFieldLabel(group.id, catalog)
    if (!isIntegerInRange(group.weight, MEDIA_QUALITY_WEIGHT_MIN, MEDIA_QUALITY_WEIGHT_MAX)) {
      issues.push({
        scope: 'group',
        groupId: group.id,
        message: `“${groupLabel}”权重需为 ${MEDIA_QUALITY_WEIGHT_MIN}–${MEDIA_QUALITY_WEIGHT_MAX} 的整数`,
      })
    }
    const itemsMap = itemLabelMap.get(group.id)
    for (const item of group.items) {
      if (!isIntegerInRange(item.points, MEDIA_QUALITY_POINTS_MIN, MEDIA_QUALITY_POINTS_MAX)) {
        const itemLabel = itemsMap?.get(item.id) ?? item.id
        issues.push({
          scope: 'item',
          groupId: group.id,
          itemId: item.id,
          message: `“${groupLabel} / ${itemLabel}”档位分需为 ${MEDIA_QUALITY_POINTS_MIN}–${MEDIA_QUALITY_POINTS_MAX} 的整数`,
        })
      }
    }
  }

  if (policy.retention) {
    const checkRuleList = (mode: MediaQualityRetentionMode, rules: readonly MediaQualityRetentionRule[]) => {
      const modeName = mode === 'priority' ? '按顺位' : '按槽位'
      const seenIds = new Set<string>()
      for (const rule of rules) {
        const cleanId = rule.id.trim()
        const cleanLabel = rule.label.trim()
        if (!cleanId || cleanId.toLowerCase() === 'fallback') {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `${modeName}规则 ID 无效且不能使用保留名 fallback`,
          })
        } else if (seenIds.has(cleanId)) {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `${modeName}规则 ID“${cleanId}”重复`,
          })
        } else {
          seenIds.add(cleanId)
        }
        if (!cleanLabel) {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `${modeName}存在未填写名称的规则`,
          })
        }
        if (mode === 'priority' && rule.capacity !== 1) {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `顺位规则“${cleanLabel || cleanId}”保留名额固定为 1`,
          })
        }
        if (mode === 'slots' && !isIntegerInRange(rule.capacity, MEDIA_QUALITY_SLOT_CAPACITY_MIN, MEDIA_QUALITY_SLOT_CAPACITY_MAX)) {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `槽位规则“${cleanLabel || cleanId}”保留名额需为 ${MEDIA_QUALITY_SLOT_CAPACITY_MIN}–${MEDIA_QUALITY_SLOT_CAPACITY_MAX} 的整数`,
          })
        }
        if (rule.enabled && countRetentionMatchConditions(rule.match) === 0) {
          issues.push({
            scope: 'retention',
            mode,
            ruleId: rule.id,
            message: `${modeName}已启用规则“${cleanLabel || cleanId}”需至少选择 1 项规格条件`,
          })
        }
      }
    }
    checkRuleList('priority', policy.retention.priorities ?? [])
    checkRuleList('slots', policy.retention.slots ?? [])
  }

  return issues
}

export interface ParsedPreviewCandidates {
  candidates: MediaQualityPreviewCandidateInput[]
  count: number
  textCount: number
  shareCount: number
  ed2kCount: number
  oversizedLines: { line: number; bytes: number; limit: number; isEd2k: boolean }[]
  error: string
}

/**
 * 解析文本行（支持文件名与完整 ED2K 混贴）并合并 115 分享单文件候选，共同受 40 条上限约束。
 */
export function parsePreviewCandidates(
  rawText: string,
  shareCandidates: readonly MediaQualityShareCandidateDraft[] = [],
): ParsedPreviewCandidates {
  const rawLines = rawText.split(/\r?\n/)
  const candidates: MediaQualityPreviewCandidateInput[] = []
  const oversizedLines: { line: number; bytes: number; limit: number; isEd2k: boolean }[] = []
  let ed2kCount = 0

  for (let index = 0; index < rawLines.length; index++) {
    const trimmed = rawLines[index].trim()
    if (!trimmed) continue
    const isEd2k = isEd2kCandidateLine(trimmed)
    const limit = isEd2k ? MEDIA_QUALITY_MAX_ED2K_BYTES : MEDIA_QUALITY_MAX_NAME_BYTES
    const bytes = utf8ByteLength(trimmed)
    if (isEd2k) ed2kCount++
    if (bytes > limit) {
      oversizedLines.push({ line: index + 1, bytes, limit, isEd2k })
    }
    candidates.push({
      id: `cand-${candidates.length + 1}`,
      name: trimmed,
    })
  }

  const textCount = candidates.length
  let shareOversizedMessage = ''

  for (let index = 0; index < shareCandidates.length; index++) {
    const item = shareCandidates[index]
    const trimmedName = item.name.trim()
    if (!trimmedName) continue
    const bytes = utf8ByteLength(trimmedName)
    if (bytes > MEDIA_QUALITY_MAX_NAME_BYTES && !shareOversizedMessage) {
      shareOversizedMessage = `115 分享候选“${trimmedName.slice(0, 24)}…”超出 ${MEDIA_QUALITY_MAX_NAME_BYTES} UTF-8 字节上限（当前 ${bytes} 字节）`
    }
    const entry: MediaQualityPreviewCandidateInput = {
      id: `share-${index + 1}`,
      name: trimmedName,
    }
    if (isPositiveDecimalIntegerString(item.sizeBytes)) {
      entry.sizeBytes = item.sizeBytes.trim()
      entry.sizeSource = item.sizeSource ?? 'share115'
    }
    candidates.push(entry)
  }

  const shareCount = candidates.length - textCount
  let error = ''
  if (candidates.length > MEDIA_QUALITY_MAX_CANDIDATES) {
    error = `单次最多评估 ${MEDIA_QUALITY_MAX_CANDIDATES} 个候选（含 115 分享文件），当前共 ${candidates.length} 项`
  } else if (oversizedLines.length > 0) {
    const first = oversizedLines[0]
    error = first.isEd2k
      ? `第 ${first.line} 行 ED2K 链接超出 ${first.limit} UTF-8 字节上限（当前 ${first.bytes} 字节）`
      : `第 ${first.line} 行超出 ${first.limit} UTF-8 字节上限（当前 ${first.bytes} 字节）`
  } else if (shareOversizedMessage) {
    error = shareOversizedMessage
  }

  return {
    candidates,
    count: candidates.length,
    textCount,
    shareCount,
    ed2kCount,
    oversizedLines,
    error,
  }
}

export interface PreviewWorkDraft {
  enabled: boolean
  kind: MediaQualityWorkKind
  tmdbId: string
  season: string
  episode: string
}

export function buildPreviewWork(draft: PreviewWorkDraft): { work?: MediaQualityPreviewWorkInput; error: string } {
  if (!draft.enabled) return { work: undefined, error: '' }

  const trimmedId = draft.tmdbId.trim()
  if (!trimmedId) {
    return { error: '已开启 Emby 在库对比，请填写 TMDB ID（或关闭在库对比）' }
  }
  const tmdbId = /^\d+$/.test(trimmedId) ? Number(trimmedId) : Number.NaN
  if (!isIntegerInRange(tmdbId, 1, MEDIA_QUALITY_TMDB_ID_MAX)) {
    return { error: `TMDB ID 需为 1–${MEDIA_QUALITY_TMDB_ID_MAX} 的整数` }
  }

  const work: MediaQualityPreviewWorkInput = {
    kind: draft.kind,
    tmdbId,
  }

  if (draft.kind === 'tv') {
    const trimmedSeason = draft.season.trim()
    if (!trimmedSeason) {
      return { error: `对比剧集在库版本时请填写季号（0–${MEDIA_QUALITY_SEASON_MAX}）` }
    }
    const season = /^\d+$/.test(trimmedSeason) ? Number(trimmedSeason) : Number.NaN
    if (!isIntegerInRange(season, 0, MEDIA_QUALITY_SEASON_MAX)) {
      return { error: `季号需为 0–${MEDIA_QUALITY_SEASON_MAX} 的整数` }
    }

    const trimmedEpisode = draft.episode.trim()
    if (!trimmedEpisode) {
      return { error: `对比剧集在库版本时请填写集号（0–${MEDIA_QUALITY_EPISODE_MAX}）` }
    }
    const episode = /^\d+$/.test(trimmedEpisode) ? Number(trimmedEpisode) : Number.NaN
    if (!isIntegerInRange(episode, 0, MEDIA_QUALITY_EPISODE_MAX)) {
      return { error: `集号需为 0–${MEDIA_QUALITY_EPISODE_MAX} 的整数` }
    }

    work.season = season
    work.episode = episode
  }

  return { work, error: '' }
}

export function resolveGroupLabel(groupId: string, catalog: readonly MediaQualityGroupDefinition[]): string {
  const matched = catalog.find(group => group.id === groupId)
  return matched?.label || FALLBACK_FIELD_LABELS[groupId] || groupId
}

export function resolveItemLabel(
  groupId: string,
  itemId: string,
  catalog: readonly MediaQualityGroupDefinition[],
): string {
  const group = catalog.find(entry => entry.id === groupId)
  const item = group?.items.find(entry => entry.id === itemId)
  return item?.label || itemId
}

export function resolveUnknownFieldLabel(fieldId: string, catalog: readonly MediaQualityGroupDefinition[]): string {
  const matchedGroup = catalog.find(group => group.id === fieldId)
  if (matchedGroup) return matchedGroup.label
  const exact = FALLBACK_FIELD_LABELS[fieldId]
  if (exact) return exact
  const lower = fieldId.toLowerCase()
  for (const [key, label] of Object.entries(FALLBACK_FIELD_LABELS)) {
    if (key.toLowerCase() === lower) return label
  }
  return fieldId
}

export function resolveEvidenceSourceLabel(source?: string): string {
  if (!source) return ''
  const trimmed = source.trim()
  if (!trimmed) return ''
  return EVIDENCE_SOURCE_LABELS[trimmed.toLowerCase()] ?? trimmed
}

export function resolveSlotStateLabel(state?: string, status?: 'ranked' | 'unclassified'): string {
  if (!state) return ''
  const trimmed = state.trim()
  if (!trimmed) return ''
  const lower = trimmed.toLowerCase()
  if (status === 'ranked' && (lower === 'inferred' || lower === 'inferred_sdr')) {
    return '无明确范围，已按文件名推定分槽'
  }
  return SLOT_STATE_LABELS[lower] ?? trimmed
}

export function resolveRetentionSlotStatus(
  slot: Pick<PartitionedSlotSection, 'status' | 'items' | 'metricStatus' | 'metricReason'>,
) {
  const { status } = slot
  if (!status) return undefined
  const lower = status.trim().toLowerCase()
  if (lower !== 'empty' || !slot.items.length) {
    return RETENTION_SLOT_STATUS_LABELS[lower] ?? { label: status, tone: 'muted' }
  }

  // 策略暂未推荐版本时，仍可返回匹配本槽的候选。
  const hasPending = slot.items.some(item => item.retentionStatus?.trim().toLowerCase() === 'pending')
  const scopeIncomparable = slot.metricStatus?.trim().toLowerCase() === 'incomparable'
    && slot.metricReason?.trim().toLowerCase() === 'scope'
  if (hasPending || scopeIncomparable) {
    return { label: '已匹配 · 待确认', tone: 'warning' }
  }
  if (slot.items.some(item => item.retentionStatus?.trim().toLowerCase() === 'protected')) {
    return { label: '必保拦截', tone: 'warning' }
  }
  return { label: '未入选', tone: 'muted' }
}

export function resolveCandidateRetentionStatus(status?: string) {
  if (!status) return undefined
  const lower = status.trim().toLowerCase()
  return CANDIDATE_RETENTION_STATUS_LABELS[lower] ?? { label: status, tone: 'muted' as const }
}

export function resolveFallbackStatusLabel(status?: string): string {
  if (!status) return ''
  const trimmed = status.trim()
  if (!trimmed) return ''
  return FALLBACK_STATUS_LABELS[trimmed.toLowerCase()] ?? trimmed
}

export function resolveDynamicRangeBadge(range?: string): { id: string; label: string } | undefined {
  if (!range) return undefined
  const lower = range.trim().toLowerCase() as MediaQualitySlotId
  const meta = MEDIA_QUALITY_SLOT_META[lower]
  return meta ? { id: lower, label: meta.label } : { id: 'custom', label: range.toUpperCase() }
}

export interface SlotMetricSummaryOptions {
  metricReason?: string
  scopeSuggestion?: string
  metricTieBreak?: boolean
}

export interface SlotMetricSummary {
  tone: 'applied' | 'muted' | 'warning'
  text: string
  detail?: string
  suggestTvScope?: boolean
}

const TIE_BREAK_DETAIL = '同分优先保留在库，其余同规格候选按实际大小/码率排序。'

/**
 * 解释单个槽位实际采用的体积/码率可比指标、不可比原因与同分定序提示；旧响应缺省新字段时返回 undefined。
 */
export function resolveSlotMetricSummary(
  metric?: string,
  metricStatus?: string,
  catalog: readonly MediaQualityGroupDefinition[] = [],
  options: SlotMetricSummaryOptions = {},
): SlotMetricSummary | undefined {
  const cleanMetric = metric?.trim() || ''
  const cleanStatus = metricStatus?.trim().toLowerCase() || ''
  const cleanReason = options.metricReason?.trim().toLowerCase() || ''
  const cleanSuggestion = options.scopeSuggestion?.trim().toLowerCase() || ''
  const tieBreak = Boolean(options.metricTieBreak)

  if (!cleanMetric && !cleanStatus && !cleanReason && !tieBreak) return undefined

  const metricLabel = cleanMetric ? resolveGroupLabel(cleanMetric, catalog) : '文件大小/视频码率'
  const withDetail = (
    tone: SlotMetricSummary['tone'],
    text: string,
    detail?: string,
    suggestTvScope?: boolean,
  ): SlotMetricSummary => {
    const summary: SlotMetricSummary = { tone, text }
    if (detail) summary.detail = detail
    if (suggestTvScope) summary.suggestTvScope = true
    return summary
  }
  const tieBreakDetail = tieBreak ? TIE_BREAK_DETAIL : undefined

  if (cleanStatus === 'applied') {
    return withDetail('applied', `已按${metricLabel}计分`, tieBreakDetail)
  }
  if (cleanStatus === 'disabled') {
    return withDetail('muted', '文件大小与视频码率未启用（权重为 0）', tieBreakDetail)
  }
  if (cleanStatus === 'missing') {
    return withDetail('warning', `${metricLabel}资料缺失，未计入本槽总分`, tieBreakDetail)
  }
  if (cleanStatus === 'incomparable') {
    if (cleanReason === 'scope') {
      const suggestTvScope = cleanSuggestion === 'tv'
      return withDetail(
        'warning',
        '自动识别无法确认这些文件属于同一作品',
        suggestTvScope
          ? '若确认它们均为同一集（如中英文文件名），可点击下方按钮切换为“同一集”重新评估；整季或不同集请勿选择。'
          : tieBreakDetail,
        suggestTvScope,
      )
    }
    if (cleanReason === 'specification') {
      return withDetail('warning', '候选实际规格不可比，未计入本槽大小/码率', tieBreakDetail)
    }
    return withDetail('warning', `${metricLabel}条件不可比，未计入本槽总分`, tieBreakDetail)
  }
  if (cleanMetric) {
    return withDetail('muted', `规模指标：${metricLabel}`, tieBreakDetail)
  }
  if (cleanStatus) {
    return withDetail('muted', `规模指标状态：${metricStatus}`, tieBreakDetail)
  }
  return { tone: 'muted', text: TIE_BREAK_DETAIL }
}

/**
 * 仅当自动模式因作品名未确认导致不可比、后端给出 tv 建议、结果未过期且未开启 Emby 对比时显示快捷确认按钮。
 */
export function canSuggestTvScopeForSlot(
  slot: Pick<PartitionedSlotSection, 'metricStatus' | 'metricReason' | 'scopeSuggestion'>,
  context: {
    comparisonKind: MediaQualityComparisonKind
    previewStale: boolean
    workEnabled: boolean
    previewing?: boolean
    disabled?: boolean
  },
): boolean {
  if (context.comparisonKind !== '' || context.previewStale || context.workEnabled) return false
  if (context.previewing || context.disabled) return false
  return (
    slot.metricStatus?.trim().toLowerCase() === 'incomparable'
    && slot.metricReason?.trim().toLowerCase() === 'scope'
    && slot.scopeSuggestion?.trim().toLowerCase() === 'tv'
  )
}

export function isEmbyCandidate(candidate: Pick<MediaQualityCandidateResult, 'id' | 'current'>): boolean {
  return Boolean(candidate.current || candidate.id.startsWith('emby:'))
}

function isDynamicRangeConflictCandidate(candidate: Pick<MediaQualityCandidateResult, 'slotState' | 'conflicts'>): boolean {
  const state = candidate.slotState?.trim().toLowerCase() ?? ''
  if (state === 'conflict') return true
  return candidate.conflicts.some(entry => DYNAMIC_RANGE_CONFLICT_KEYS.has(entry.trim().toLowerCase()))
}

export function isRankedInferredSdrCandidate(candidate: MediaQualityCandidateResult): boolean {
  if (candidate.status !== 'ranked') return false
  const range = (candidate.dynamicRange ?? candidate.slotId)?.trim().toLowerCase()
  if (range !== 'sdr') return false
  if (isDynamicRangeConflictCandidate(candidate)) return false
  const state = candidate.slotState?.trim().toLowerCase() ?? ''
  return state === 'inferred' || state === 'inferred_sdr'
}

export function isInferredSdrCandidate(candidate: MediaQualityCandidateResult): boolean {
  if (candidate.status !== 'unclassified') return false
  if (isDynamicRangeConflictCandidate(candidate)) return false
  const state = candidate.slotState?.trim().toLowerCase() ?? ''
  return candidate.slotHint === 'sdr' && (state === 'inferred' || state === 'inferred_sdr')
}

export function resolveUnclassifiedReason(candidate: MediaQualityCandidateResult): string {
  if (candidate.retentionReason?.trim()) {
    return candidate.retentionReason.trim()
  }
  if (isDynamicRangeConflictCandidate(candidate)) {
    return '识别到相互冲突的动态范围信息。'
  }
  if (isInferredSdrCandidate(candidate)) {
    return '缺少明确的动态范围标记，当前分辨率或片源也未达到推定进入 SDR 槽的条件。'
  }
  return '当前信息缺少足够的动态范围证据。'
}

export interface PartitionedSlotSection {
  id: string
  label: string
  subtitle: string
  capacity?: number
  status?: string
  fallback?: boolean
  recommendedIds: Set<string>
  items: MediaQualityCandidateResult[]
  recommendedCount: number
  metric?: string
  metricStatus?: string
  metricReason?: string
  scopeSuggestion?: string
  metricTieBreak?: boolean
}

export interface PartitionedPreviewResults {
  mode?: string
  fallbackStatus?: string
  primaryWinners: { candidate: MediaQualityCandidateResult; slotLabel: string; fallback: boolean }[]
  slots: PartitionedSlotSection[]
  protectedCandidates: MediaQualityCandidateResult[]
  excludedCandidates: MediaQualityCandidateResult[]
  notSelectedCandidates: MediaQualityCandidateResult[]
  unclassified: MediaQualityCandidateResult[]
  totalCandidates: number
  embyCount: number
}

function isLegacyThreeSlotResponse(response: MediaQualityPreviewResponse): boolean {
  if (response.mode || response.fallbackStatus) return false
  const rawSlots = Array.isArray(response.slots) ? response.slots : []
  const candidates = Array.isArray(response.candidates) ? response.candidates : []
  const hasRetentionSlotMeta = rawSlots.some(slot =>
    Boolean(slot.label || slot.status || slot.fallback || slot.capacity !== undefined)
    || !MEDIA_QUALITY_SLOT_ORDER.includes(slot.id as MediaQualitySlotId),
  )
  const hasRetentionCandidateMeta = candidates.some(item => Boolean(item.retentionStatus || item.retentionReason))
  return !hasRetentionSlotMeta && !hasRetentionCandidateMeta
}

export function partitionPreviewResults(response: MediaQualityPreviewResponse): PartitionedPreviewResults {
  const candidates = Array.isArray(response.candidates) ? response.candidates : []
  const rawSlots = Array.isArray(response.slots) ? response.slots : []
  const candidateMap = new Map(candidates.map(item => [item.id, item]))
  const placedIds = new Set<string>()
  const legacyMode = isLegacyThreeSlotResponse(response)

  const slots: PartitionedSlotSection[] = legacyMode
    ? MEDIA_QUALITY_SLOT_ORDER.map(slotId => {
        const slot = rawSlots.find(entry => entry.id === slotId)
        return buildSlotSection(slotId, slot, candidates, candidateMap, placedIds, true)
      })
    : rawSlots.map(slot => buildSlotSection(slot.id, slot, candidates, candidateMap, placedIds, false))

  const protectedCandidates: MediaQualityCandidateResult[] = []
  const excludedCandidates: MediaQualityCandidateResult[] = []
  const notSelectedCandidates: MediaQualityCandidateResult[] = []
  const unclassified: MediaQualityCandidateResult[] = []

  for (const candidate of candidates) {
    if (placedIds.has(candidate.id)) continue
    const rStatus = candidate.retentionStatus?.trim().toLowerCase()
    if (rStatus === 'protected') {
      protectedCandidates.push(candidate)
    } else if (rStatus === 'excluded') {
      excludedCandidates.push(candidate)
    } else if (rStatus === 'not-selected') {
      notSelectedCandidates.push(candidate)
    } else {
      unclassified.push(candidate)
    }
  }

  const primaryWinners: { candidate: MediaQualityCandidateResult; slotLabel: string; fallback: boolean }[] = []
  if (!legacyMode) {
    for (const slot of slots) {
      for (const item of slot.items) {
        const rStatus = item.retentionStatus?.trim().toLowerCase()
        if (slot.recommendedIds.has(item.id) || rStatus === 'selected' || rStatus === 'fallback') {
          primaryWinners.push({
            candidate: item,
            slotLabel: slot.label,
            fallback: Boolean(slot.fallback || rStatus === 'fallback'),
          })
        }
      }
    }
  }

  return {
    mode: response.mode,
    fallbackStatus: response.fallbackStatus,
    primaryWinners,
    slots,
    protectedCandidates,
    excludedCandidates,
    notSelectedCandidates,
    unclassified,
    totalCandidates: candidates.length,
    embyCount: candidates.filter(isEmbyCandidate).length,
  }
}

function buildSlotSection(
  slotId: string,
  slot: MediaQualitySlotResult | undefined,
  candidates: readonly MediaQualityCandidateResult[],
  candidateMap: ReadonlyMap<string, MediaQualityCandidateResult>,
  placedIds: Set<string>,
  legacyMode: boolean,
): PartitionedSlotSection {
  const recommendedIds = new Set(slot?.candidateIds ?? [])
  const orderedIds = slot?.rankedCandidateIds?.length ? slot.rankedCandidateIds : (slot?.candidateIds ?? [])
  const items: MediaQualityCandidateResult[] = []

  for (const id of orderedIds) {
    const candidate = candidateMap.get(id)
    if (!candidate) continue
    if (legacyMode && candidate.status !== 'ranked') continue
    if (!placedIds.has(id)) {
      items.push(candidate)
      placedIds.add(id)
    }
  }

  // 兜底：若服务端返回了带 slotId 但未列入 rankedCandidateIds 的候选，保留展示不丢失。
  for (const candidate of candidates) {
    if (candidate.slotId !== slotId || placedIds.has(candidate.id)) continue
    if (legacyMode && candidate.status !== 'ranked') continue
    const rStatus = candidate.retentionStatus?.trim().toLowerCase()
    if (!legacyMode && (rStatus === 'protected' || rStatus === 'excluded' || rStatus === 'pending')) continue
    items.push(candidate)
    placedIds.add(candidate.id)
  }

  const isFallback = Boolean(slot?.fallback || slotId === 'fallback')
  const legacyMeta = MEDIA_QUALITY_SLOT_META[slotId as MediaQualitySlotId]
  const label = slot?.label?.trim() || (isFallback ? '兜底保留' : legacyMeta?.label || slotId)
  const subtitle = !slot?.label && legacyMeta ? legacyMeta.subtitle : ''

  return {
    id: slotId,
    label,
    subtitle,
    capacity: slot?.capacity,
    status: slot?.status,
    fallback: isFallback || undefined,
    recommendedIds,
    items,
    recommendedCount: items.filter(item => recommendedIds.has(item.id)).length,
    metric: slot?.metric,
    metricStatus: slot?.metricStatus,
    metricReason: slot?.metricReason,
    scopeSuggestion: slot?.scopeSuggestion,
    metricTieBreak: slot?.metricTieBreak,
  }
}
