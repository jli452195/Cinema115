import type {
  EpisodeFillApplyRequest,
  EpisodeFillErrorBody,
  EpisodeFillJobResponse,
  EpisodeFillJobsResponse,
  EpisodeFillPlanRequest,
  EpisodeFillPlanResponse,
  EpisodeFillProbeRequest,
} from '../types/episodeFill'

interface AdminRequestError extends Error {
  status?: number
  responseData?: Partial<EpisodeFillErrorBody> | null
}

async function adminJSONRequest<T>(token: string, url: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(url, {
    ...init,
    cache: 'no-store',
    headers: {
      Authorization: `Bearer ${token}`,
      ...(init.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }),
    },
  })
  if (response.status === 204) return undefined as T
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    const message = response.status === 401
      ? '管理员登录已过期，请返回首页重新登录'
      : data?.error ?? `请求失败（HTTP ${response.status}）`
    throw Object.assign(new Error(message), { status: response.status, responseData: data })
  }
  if (!data) {
    throw Object.assign(new Error('接口未返回有效数据，请检查后端服务'), { status: response.status })
  }
  return data as T
}

/**
 * 试算剧集缺集补齐计划（返回每集唯一候选、分片与配置就绪态）。
 */
export function planEpisodeFill(
  token: string,
  tmdbId: string,
  payload: EpisodeFillPlanRequest,
  signal?: AbortSignal,
): Promise<EpisodeFillPlanResponse> {
  return adminJSONRequest<EpisodeFillPlanResponse>(
    token,
    `/api/admin/library/tv/${encodeURIComponent(tmdbId)}/episode-fill/plan`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    },
  )
}

/**
 * 按预算按需探测未标集数/疑似合集的 115 分享链接，并返回刷新后的补缺计划。
 */
export function probeEpisodeFill(
  token: string,
  tmdbId: string,
  payload: EpisodeFillProbeRequest,
  signal?: AbortSignal,
): Promise<EpisodeFillPlanResponse> {
  return adminJSONRequest<EpisodeFillPlanResponse>(
    token,
    `/api/admin/library/tv/${encodeURIComponent(tmdbId)}/episode-fill/probe`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    },
  )
}

/**
 * 确认提交缺集补齐父任务（按 requestId 幂等，配置或缺集变化时返回 409）。
 */
export function applyEpisodeFill(
  token: string,
  tmdbId: string,
  payload: EpisodeFillApplyRequest,
  signal?: AbortSignal,
): Promise<EpisodeFillJobResponse> {
  return adminJSONRequest<EpisodeFillJobResponse>(
    token,
    `/api/admin/library/tv/${encodeURIComponent(tmdbId)}/episode-fill/apply`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    },
  )
}

/**
 * 查询单个补缺集父任务的实时聚合状态。
 */
export function fetchEpisodeFillJob(
  token: string,
  jobId: string,
  signal?: AbortSignal,
): Promise<EpisodeFillJobResponse> {
  return adminJSONRequest<EpisodeFillJobResponse>(
    token,
    `/api/admin/episode-fill/jobs/${encodeURIComponent(jobId)}`,
    {
      method: 'GET',
      signal,
    },
  )
}

/**
 * 拉取当前剧集最近的补缺集任务列表，用于弹窗打开时恢复在途进度。
 */
export function fetchTVEpisodeFillJobs(
  token: string,
  tmdbId: string,
  options: { limit?: number; signal?: AbortSignal } = {},
): Promise<EpisodeFillJobsResponse> {
  const limit = options.limit ?? 5
  const query = new URLSearchParams({ limit: String(limit) })
  return adminJSONRequest<EpisodeFillJobsResponse>(
    token,
    `/api/admin/library/tv/${encodeURIComponent(tmdbId)}/episode-fill/jobs?${query.toString()}`,
    {
      method: 'GET',
      signal: options.signal,
    },
  )
}

export function dismissEpisodeFillJob(token: string, jobId: string, signal?: AbortSignal) {
  return adminJSONRequest<EpisodeFillJobResponse>(
    token,
    `/api/admin/episode-fill/jobs/${encodeURIComponent(jobId)}/dismiss`,
    { method: 'POST', signal },
  )
}

export function getEpisodeFillErrorStatus(error: unknown): number | undefined {
  if (!error || typeof error !== 'object') return undefined
  const status = (error as AdminRequestError).status
  return typeof status === 'number' ? status : undefined
}

export function getEpisodeFillErrorCode(error: unknown): string | undefined {
  if (!error || typeof error !== 'object') return undefined
  const code = (error as AdminRequestError).responseData?.code
  return typeof code === 'string' && code ? code : undefined
}

export function getEpisodeFillErrorMessage(error: unknown, fallback = '请求失败，请稍后重试'): string {
  if (error instanceof Error && error.message) return error.message
  if (typeof error === 'string' && error) return error
  return fallback
}

export function isEpisodeFillAbortError(error: unknown): boolean {
  return error instanceof Error && error.name === 'AbortError'
}

export function isEpisodeFillConflictError(error: unknown): boolean {
  return getEpisodeFillErrorStatus(error) === 409
}

// 网络中断或 5xx 响应可能发生在服务端落库之后，保留原 requestId 供核实。
export function isEpisodeFillUnknownOutcomeError(error: unknown): boolean {
  if (isEpisodeFillAbortError(error)) return false
  const status = getEpisodeFillErrorStatus(error)
  return status === undefined || status === 0 || status === 408 || status >= 500 || (status >= 200 && status < 300)
}
