export interface MediaLibraryItem { ItemId: string; Name: string; CollectionType: string }

const typeLabels = new Map([
  ['movies', '电影'], ['tvshows', '剧集'], ['music', '音乐'], ['mixed', '混合'],
  ['homevideos', '家庭视频'], ['musicvideos', '音乐视频'], ['boxsets', '合集'],
  ['books', '图书'], ['audiobooks', '有声书'],
])

export function formatLibraryType(type: string): string {
  const value = type?.trim() || ''
  return typeLabels.get(value.toLowerCase()) ?? (value || '媒体库')
}

export function libraryIconKind(type: string): 'movies' | 'tvshows' | 'music' | 'folder' {
  switch (type?.trim().toLowerCase()) {
    case 'movies': return 'movies'
    case 'tvshows': return 'tvshows'
    case 'music':
    case 'musicvideos': return 'music'
    default: return 'folder'
  }
}

export function filterLibraries(libraries: MediaLibraryItem[], query: string) {
  const term = query.trim().toLowerCase()
  if (!term) return libraries
  return libraries.filter(({ Name, CollectionType }) =>
    [Name, CollectionType, formatLibraryType(CollectionType)].some(value => value?.toLowerCase().includes(term)))
}

export function missingLibraryIds(selected: string[], libraries: MediaLibraryItem[]) {
  const available = new Set(libraries.map(item => item.ItemId))
  return selected.filter(id => !available.has(id))
}

// 搜索中的批量操作只修改当前结果；失效项也需明确移除。
export function updateLibrarySelection(selected: string[], ids: string[], checked: boolean) {
  const next = new Set(selected)
  for (const id of ids) {
    if (checked) next.add(id)
    else next.delete(id)
  }
  return [...next]
}
