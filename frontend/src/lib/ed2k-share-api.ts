import { p115Request } from './p115-api'
import type {
  ED2KShareCreateTaskPayload,
  ED2KShareErrorBody,
  ED2KShareRevisionPayload,
  ED2KShareStateResponse,
  ED2KShareTaskResponse,
} from '../types/ed2kShare'

interface P115RequestError extends Error {
  status?: number
  responseData?: Partial<ED2KShareErrorBody> | null
}

function ed2kShareRequest<T>(token: string, suffix: string, init: RequestInit = {}): Promise<T> {
  return p115Request<T>(token, `ed2k-share${suffix}`, init)
}

/**
 * 拉取 ED2K 转 115 分享配置状态与分页批次摘要。
 */
export function fetchED2KShareState(
  token: string,
  options: { limit?: number; offset?: number; signal?: AbortSignal } = {},
): Promise<ED2KShareStateResponse> {
  const limit = options.limit ?? 20
  const offset = options.offset ?? 0
  const query = new URLSearchParams({ limit: String(limit), offset: String(offset) })
  return ed2kShareRequest<ED2KShareStateResponse>(token, `?${query.toString()}`, {
    method: 'GET',
    signal: options.signal,
  })
}

/**
 * 提交新的 ED2K 转 115 分享批次（或使用同一 requestId + payload 幂等确认原批次）。
 */
export function createED2KShareTask(
  token: string,
  payload: ED2KShareCreateTaskPayload,
  signal?: AbortSignal,
): Promise<ED2KShareTaskResponse> {
  return ed2kShareRequest<ED2KShareTaskResponse>(token, '/tasks', {
    method: 'POST',
    body: JSON.stringify(payload),
    signal,
  })
}

/**
 * 获取单个批次的完整条目详情。
 */
export function fetchED2KShareTask(
  token: string,
  taskId: string,
  signal?: AbortSignal,
): Promise<ED2KShareTaskResponse> {
  return ed2kShareRequest<ED2KShareTaskResponse>(token, `/tasks/${encodeURIComponent(taskId)}`, {
    method: 'GET',
    signal,
  })
}

/**
 * 重试整个批次（携带 revision 防并发覆盖；已发布时后端复用原分享链接）。
 */
export function retryED2KShareTask(
  token: string,
  taskId: string,
  payload: ED2KShareRevisionPayload,
): Promise<ED2KShareTaskResponse> {
  return ed2kShareRequest<ED2KShareTaskResponse>(
    token,
    `/tasks/${encodeURIComponent(taskId)}/retry`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    },
  )
}

/**
 * 仅发布已就绪条目并排除其余条目（携带 revision 防并发覆盖）。
 */
export function publishReadyED2KShareTask(
  token: string,
  taskId: string,
  payload: ED2KShareRevisionPayload,
): Promise<ED2KShareTaskResponse> {
  return ed2kShareRequest<ED2KShareTaskResponse>(
    token,
    `/tasks/${encodeURIComponent(taskId)}/publish-ready`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    },
  )
}

export function deleteED2KShareTask(token: string, taskId: string, revision: number, signal?: AbortSignal) {
  const query = new URLSearchParams({ revision: String(revision) })
  return ed2kShareRequest<void>(token, `/tasks/${encodeURIComponent(taskId)}?${query}`, { method: 'DELETE', signal })
}

export function getED2KShareErrorStatus(error: unknown): number | undefined {
  if (!error || typeof error !== 'object') return undefined
  const status = (error as P115RequestError).status
  return typeof status === 'number' ? status : undefined
}

export function getED2KShareErrorCode(error: unknown): string | undefined {
  if (!error || typeof error !== 'object') return undefined
  const code = (error as P115RequestError).responseData?.code
  return typeof code === 'string' && code ? code : undefined
}

export function getED2KShareErrorMessage(error: unknown, fallback = '请求失败，请稍后重试'): string {
  if (error instanceof Error && error.message) return error.message
  if (typeof error === 'string' && error) return error
  return fallback
}

export function isED2KShareAbortError(error: unknown): boolean {
  return error instanceof Error && error.name === 'AbortError'
}

export function isED2KShareUnauthorizedError(error: unknown): boolean {
  return getED2KShareErrorStatus(error) === 401
}

export function isED2KShareConflictError(error: unknown): boolean {
  return getED2KShareErrorStatus(error) === 409
}

// 网络和服务端错误可能发生在任务持久化之后，用原请求编号确认结果。
export function isED2KShareUnknownOutcomeError(error: unknown): boolean {
  if (isED2KShareAbortError(error)) return false
  const status = getED2KShareErrorStatus(error)
  return status === undefined || status === 0 || status === 408 || status >= 500 || (status >= 200 && status < 300)
}
