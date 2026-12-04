import type { RouteLocationRaw } from 'vue-router'

type MediaKind = 'movie' | 'tv'

const posterPath = /^\/api\/tmdb\/image\/(?:w185|w300|w342|w500)\/([A-Za-z0-9_-]+\.[A-Za-z]+)$/

export function mediaDetailPosterPath(value: unknown): string {
  if (typeof value !== 'string' || !value || /[?#\s]/.test(value)) return ''

  let path = value
  if (!path.startsWith('/')) {
    if (typeof window === 'undefined') return ''
    try {
      const url = new URL(path)
      if (url.origin !== window.location.origin || url.username || url.password) return ''
      path = url.pathname
    } catch {
      return ''
    }
  }

  const filename = posterPath.exec(path)?.[1]
  return filename && filename.length <= 160 && /\.(?:jpe?g|png|webp)$/i.test(filename) ? path : ''
}

export function loadedMediaDetailPoster(event: Event, expectedURL: string): string {
  const image = event.currentTarget
  if (!(image instanceof HTMLImageElement) || !image.naturalWidth) return ''
  const loaded = mediaDetailPosterPath(image.currentSrc)
  return loaded === mediaDetailPosterPath(expectedURL) ? loaded : ''
}

export function mediaDetailLink(kind: MediaKind, id: number | string, loadedPoster?: string): RouteLocationRaw {
  const path = `/${kind}/${id}`
  const url = mediaDetailPosterPath(loadedPoster)
  return url ? { path, state: { mediaDetailPoster: { kind, id: String(id), url } } } : path
}

export function mediaDetailPosterFromState(state: unknown, kind: MediaKind, id: string): string {
  if (!state || typeof state !== 'object' || !('mediaDetailPoster' in state)) return ''
  const entry = state.mediaDetailPoster
  if (!entry || typeof entry !== 'object') return ''
  const poster = entry as Partial<{ kind: MediaKind; id: string; url: string }>
  // 路由记录只提供当前作品的海报提示，详情接口仍决定正式内容。
  return poster.kind === kind && poster.id === id ? mediaDetailPosterPath(poster.url) : ''
}
