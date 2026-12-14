import type {
  EpisodeCoordinate,
  EpisodeFillCandidateInput,
  EpisodeFillDelivery,
  EpisodeFillJob,
  EpisodeFillJobStage,
  EpisodeFillJobStatus,
  EpisodeFillPlannedEpisode,
} from '../types/episodeFill'
import { formatEpisodeRanges } from '../types/seasonLibrary'
import type { TelegramFile } from './telegramFiles'

export interface SeasonPlannedGroup {
  season: number
  episodes: EpisodeFillPlannedEpisode[]
  rangeLabel: string
}

export interface SeasonUncoveredGroup {
  season: number
  episodes: number[]
  rangeLabel: string
}

/**
 * 生成补缺集提交幂等请求号（efe_ + 32 位十六进制）。
 */
export function episodeFillRequestID(): string {
  const bytes = new Uint8Array(16)
  if (globalThis.crypto?.getRandomValues) {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256)
  }
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return `efe_${hex}`
}

export function episodeKey(season: number, episode: number): string {
  return `${season}:${episode}`
}

export function formatEpisodeCode(season: number, episode: number): string {
  return `S${String(season).padStart(2, '0')}E${String(episode).padStart(2, '0')}`
}

export function formatByteSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return ''
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let value = bytes
  let index = 0
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024
    index++
  }
  return `${value >= 100 || index === 0 ? value.toFixed(0) : value.toFixed(2).replace(/\.?0+$/, '')} ${units[index]}`
}

/**
 * 将弹窗当前 ED2K 文件列表转换为后端 plan 接口的候选载荷。
 */
export function buildED2KEpisodeFillCandidates(files: readonly TelegramFile[]): EpisodeFillCandidateInput[] {
  return files.map(file => ({
    id: file.id,
    url: file.url,
    name: file.name,
    version: file.version,
    versionKey: file.versionKey,
    season: file.season,
    episode: file.episodeNumber,
    ambiguousEpisode: !!file.ambiguousEpisode,
  }))
}

/**
 * 将已规划的剧集按季分组并生成区间文案。
 */
export function groupPlannedEpisodesBySeason(episodes: readonly EpisodeFillPlannedEpisode[]): SeasonPlannedGroup[] {
  const bySeason = new Map<number, EpisodeFillPlannedEpisode[]>()
  for (const item of episodes) {
    const list = bySeason.get(item.season)
    if (list) list.push(item)
    else bySeason.set(item.season, [item])
  }
  return [...bySeason.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([season, list]) => {
      const sorted = [...list].sort((a, b) => a.episode - b.episode)
      return {
        season,
        episodes: sorted,
        rangeLabel: formatEpisodeRanges(sorted.map(item => item.episode)),
      }
    })
}

/**
 * 将未找到资源的缺集按季分组并格式化区间。
 */
export function groupUncoveredEpisodesBySeason(episodes: readonly EpisodeCoordinate[]): SeasonUncoveredGroup[] {
  const bySeason = new Map<number, number[]>()
  for (const item of episodes) {
    const list = bySeason.get(item.season)
    if (list) list.push(item.episode)
    else bySeason.set(item.season, [item.episode])
  }
  return [...bySeason.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([season, list]) => ({
      season,
      episodes: [...new Set(list)].sort((a, b) => a - b),
      rangeLabel: formatEpisodeRanges(list),
    }))
}

export function isEpisodeFillJobActive(job: Pick<EpisodeFillJob, 'status' | 'stage'> | undefined): boolean {
  if (!job) return false
  if (job.status === 'queued' || job.status === 'running' || job.status === 'written') return true
  return job.stage === 'queued' || job.stage === 'preparing' || job.stage === 'publishing' || job.stage === 'refreshing_emby'
}

export function episodeFillDeliveryLabel(delivery?: EpisodeFillDelivery): string {
  switch (delivery) {
    case 'ed2k_strm':
      return 'ED2K STRM'
    case 'cloud_download':
      return '云下载'
    default:
      return '分享 STRM'
  }
}

export function episodeFillDeliveryRoute(delivery?: EpisodeFillDelivery): string {
  switch (delivery) {
    case 'ed2k_strm':
      return '/115/ed2k-strm'
    case 'cloud_download':
      return '/115/cloud-download'
    default:
      return '/115/ed2k-share'
  }
}

export function episodeFillDeliveryLinkLabel(delivery?: EpisodeFillDelivery): string {
  switch (delivery) {
    case 'ed2k_strm':
      return '查看 STRM 任务'
    case 'cloud_download':
      return '查看云下载'
    default:
      return '查看分享任务'
  }
}

export function episodeFillStageLabel(
  stage: EpisodeFillJobStage,
  status: EpisodeFillJobStatus,
  delivery?: EpisodeFillDelivery,
): string {
  if (status === 'in_library' || stage === 'in_library') return 'Emby 已入库'
  if (status === 'failed' || stage === 'failed') return '补缺失败'
  if (status === 'attention' || stage === 'attention') return '需人工核查'
  if (status === 'partial') return '部分完成'
  switch (stage) {
    case 'queued':
      return '已受理'
    case 'preparing':
      return delivery === 'ed2k_strm' ? '校验并生成 STRM' : delivery === 'cloud_download' ? '提交云下载中' : '离线准备中'
    case 'publishing':
      return delivery === 'ed2k_strm' ? '写入 ED2K STRM' : '创建分享与 STRM'
    case 'written':
      return delivery === 'cloud_download' ? '已提交云下载' : 'STRM 已写入'
    case 'refreshing_emby':
      return '等待 Emby 入库'
    default:
      return '处理中'
  }
}

export function episodeFillStatusTone(status: EpisodeFillJobStatus): 'info' | 'success' | 'warning' | 'error' {
  switch (status) {
    case 'in_library':
      return 'success'
    case 'failed':
      return 'error'
    case 'attention':
    case 'partial':
      return 'warning'
    default:
      return 'info'
  }
}
