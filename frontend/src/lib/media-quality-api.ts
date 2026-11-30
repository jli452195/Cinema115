import type {
  MediaQualityPreviewRequest,
  MediaQualityPreviewResponse,
  MediaQualitySaveRequest,
  MediaQualitySettingsResponse,
  Share115FilesRequest,
  Share115FilesResponse,
} from '../types/mediaQuality'

export class MediaQualityRequestError extends Error {
  constructor(message: string, readonly status: number) {
    super(message)
    this.name = 'MediaQualityRequestError'
  }
}

async function adminJsonRequest<T>(token: string, url: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(url, {
    ...init,
    cache: 'no-store',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      ...(init.headers || {}),
    },
  })
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    const message = response.status === 401
      ? '登录已过期，请重新登录'
      : (typeof data?.error === 'string' && data.error.trim()) || `请求失败（HTTP ${response.status}）`
    throw new MediaQualityRequestError(message, response.status)
  }
  if (!data || typeof data !== 'object') {
    throw new MediaQualityRequestError('接口未返回有效数据，请重试', response.status)
  }
  return data as T
}

export function mediaQualityRequest<T>(token: string, path = '', init: RequestInit = {}): Promise<T> {
  return adminJsonRequest<T>(token, `/api/admin/media-quality${path}`, init)
}

export function fetchMediaQualitySettings(token: string, signal?: AbortSignal) {
  return mediaQualityRequest<MediaQualitySettingsResponse>(token, '', { signal })
}

export function saveMediaQualityPolicy(token: string, body: MediaQualitySaveRequest, signal?: AbortSignal) {
  return mediaQualityRequest<MediaQualitySettingsResponse>(token, '', {
    method: 'PUT',
    body: JSON.stringify(body),
    signal,
  })
}

export function previewMediaQuality(token: string, body: MediaQualityPreviewRequest, signal?: AbortSignal) {
  return mediaQualityRequest<MediaQualityPreviewResponse>(token, '/preview', {
    method: 'POST',
    body: JSON.stringify(body),
    signal,
  })
}

/**
 * 只读浏览 115 分享目录与单文件大小，不触发转存、下载或 STRM 写入。
 */
export function listP115ShareFiles(token: string, body: Share115FilesRequest, signal?: AbortSignal) {
  return adminJsonRequest<Share115FilesResponse>(token, '/api/admin/p115/share/files', {
    method: 'POST',
    body: JSON.stringify(body),
    signal,
  })
}
