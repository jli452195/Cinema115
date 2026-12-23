// 这两类表单都只包含标量。未编辑的字段跟随远端，双方改成同一值时视为已同步。
export function mergeEmbySettings<T extends object>(initial: T, draft: T, latest: T) {
  let conflict = false
  for (const key in latest) {
    if (draft[key] === initial[key]) draft[key] = latest[key]
    else if (initial[key] !== latest[key] && draft[key] !== latest[key]) conflict = true
  }
  return conflict
}

export function changedEmbySettings<T extends object>(initial: T, draft: T): Partial<T> {
  const changes: Partial<T> = {}
  for (const key in draft) {
    if (draft[key] !== initial[key]) changes[key] = draft[key]
  }
  return changes
}

export function normalizeEmbyUrl(url: string) {
  return url.trim().replace(/\/+$/, '')
}
