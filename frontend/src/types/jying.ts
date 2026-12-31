// 聚影（JuYing）免 AppID 个人接口前后端通信类型与请求封装。

export type JyingRoute = 'cn' | 'global'

export interface JyingConfigView {
  route: JyingRoute
  baseUrl: string
  configured: boolean
  apiKeyMasked: string
  cooldownUntil?: string
}

export interface JyingConfigInput {
  route: JyingRoute
  apiKey: string
}

export interface JyingCheckinStats {
  checkedToday: boolean
  myTotalDays: number
  rewardPoints: number
  today: string
  nextResetAt: string
  todayCheckinCount: number
  totalCheckinUsers: number
}

export interface JyingCheckinResult {
  checkedToday: boolean
  alreadyChecked: boolean
  pointsAwarded: number
  message: string
  myTotalDays: number
  today: string
  nextResetAt: string
  todayCheckinCount: number
  totalCheckinUsers: number
}

export interface JyingSpecBadgeItem {
  code: string
  label: string
  category: string
}

export interface JyingAvailableSpecBadge extends JyingSpecBadgeItem {
  count: number
}

export interface JyingResourceSpecs {
  resolution?: string
  hdr?: string
  audio?: string[]
  source?: string
  codec?: string
  subtitleLanguage?: string
  subtitleType?: string
  fileSize?: string
  seasonSpan?: string
  episodeRange?: string
}

export interface JyingResource {
  id: number
  type: string
  typeLabel: string
  category: 'pan' | 'magnet' | 'ed2k'
  rawType?: string
  url: string
  password?: string
  linkExposed: boolean
  linkHiddenReason?: string
  size?: string
  resolution?: string
  resolutionLabel?: string
  packageKind?: string
  packageKindLabel?: string
  matchScore?: number | null
  specs?: JyingResourceSpecs
  specBadges?: string[]
  specBadgeItems?: JyingSpecBadgeItem[]
}

export interface JyingMovieCandidate {
  id: number
  title: string
  originalTitle?: string
  movieType: string
  releaseYear?: number
  resourceCount: number
  isPrimaryMatch?: boolean
  webUrl?: string
}

export interface JyingMovieDetail extends JyingMovieCandidate {
  tmdbId?: string
  tmdbMediaType?: string
  imdbId?: string
  seasonCount?: number | null
  episodeCount?: number | null
}

export interface JyingSearchResult {
  matchedBy: 'tmdb' | 'imdb' | 'title' | 'original' | ''
  query: string
  movie: JyingMovieDetail | null
  candidates: JyingMovieCandidate[]
  resources: JyingResource[]
  availableSpecBadges: JyingAvailableSpecBadge[]
  hasMore: boolean
  totalResources: number
  cached: boolean
  cacheExpiresAt?: string
}

export class JyingError extends Error {
  constructor(
    message: string,
    public code: string,
    public status: number,
    public retryAfterSeconds = 0,
    public cooldownUntil = '',
  ) {
    super(message)
  }
}

export async function jyingRequest<T>(
  token: string,
  path: string,
  signal: AbortSignal,
  method: 'GET' | 'POST' | 'DELETE' = 'GET',
  body?: object,
): Promise<T> {
  const timeoutMs = path === 'search' ? 65000 : 30000
  const response = await fetch(`/api/admin/jying/${path}`, {
    method,
    signal: AbortSignal.any([signal, AbortSignal.timeout(timeoutMs)]),
    cache: 'no-store',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = await response.json().catch(() => null)
  if (!response.ok || !data) {
    const message = response.status === 401
      ? '管理员登录已过期，请重新登录'
      : data?.error || `聚影请求失败（HTTP ${response.status}）`
    throw new JyingError(
      message,
      data?.code || 'UPSTREAM_ERROR',
      response.status,
      Number(data?.retryAfterSeconds) || 0,
      typeof data?.cooldownUntil === 'string' ? data.cooldownUntil : '',
    )
  }
  return data as T
}
