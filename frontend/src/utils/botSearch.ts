import type { BotCallbackAction, BotED2KFile, BotResolveResult, BotResourceVersion, BotSearchResult, BotVersionLink } from '../types/telegramUser'
import { normalize115Share } from './shareLink'
import { telegramFiles, type TelegramFile } from './telegramFiles'

function botLinkLabels(links: BotVersionLink[]): BotVersionLink[] {
  const labels = links.map(link => link.label?.trim() || '链接')
  return links.map((link, index) => {
    const label = labels[index]!
    return { ...link, label: labels.indexOf(label) !== labels.lastIndexOf(label) ? label + ' ' + (index + 1) : label }
  })
}

export function botVersionsFromResult(result: BotSearchResult, fallbackTitle: string): BotResourceVersion[] {
  if (result.versions?.length) return result.versions.map(version => ({
    ...version,
    groupTitle: version.groupTitle || version.title || fallbackTitle,
    links: botLinkLabels((version.links || []).flatMap(link => {
      if (!link.url) return link.id ? [link] : []
      const url = normalize115Share(link.url)
      return url ? [{ ...link, url }] : []
    })),
  }))
  // 仅有扁平字段时，按资源编号取链，避免把全页链接当成同一个分享。
  const items = result.items?.filter(item => item.kind === 'resource')
  if (items?.length) return items.map(({ id, title, size, tmdbId }) => ({
    id, title, groupTitle: title || fallbackTitle, size, tmdbId, links: [{ id, label: '链接' }],
  }))
  return (result.links || []).map(normalize115Share).filter(Boolean).map((url, index) => {
    const id = 'link:' + index + ':' + url
    return { id, groupTitle: fallbackTitle, title: '资源 ' + (index + 1), links: [{ id, label: '链接', url }] }
  })
}

export function botVersionDetails(version: BotResourceVersion) {
  const { groupTitle, title, quality, spec, metadata } = version
  const heading = groupTitle.replace(/\{tmdb-\d+\}/gi, '').trim() || groupTitle
  const size = version.size || metadata?.size
  const resolution = quality || metadata?.resolution
  // 新版 title 是分组名、画质和规格的合并值，优先展示结构化字段。
  const details: string[] = []
  const compact = (value: string) => value.toLowerCase().replace(/\s+/g, '')
  const description = spec || title.replace(groupTitle, '').replace(resolution || '', '').replace(size || '', '').trim()
  for (const part of [description, metadata?.episode, ...(metadata?.specs || [])]) {
    if (part && ![groupTitle, resolution, size, ...details].some(value => value && compact(value).includes(compact(part)))) details.push(part)
  }
  return {
    heading, details,
    quality: resolution && !compact(groupTitle).includes(compact(resolution)) ? resolution : '',
    size: size && !compact(groupTitle).includes(compact(size)) ? size : '',
  }
}

export function orderBotVersions(versions: BotResourceVersion[], tmdbId: string, locked: string[]) {
  const positions = new Map(locked.map((id, index) => [id, index]))
  return versions.filter(version => version.links.length).sort((a, b) =>
    (positions.get(a.id) ?? Infinity) - (positions.get(b.id) ?? Infinity)
    || Number(b.tmdbId === tmdbId) - Number(a.tmdbId === tmdbId))
}

export function filterBotVersions(versions: BotResourceVersion[], query: string) {
  if (!query.trim()) return versions
  const words = query.toLowerCase().trim().split(/\s+/)
  return versions.filter(version => {
    const text = [version.groupTitle, version.title, version.quality, version.spec, version.size, version.tmdbId,
      ...Object.values(version.metadata || {}).flat(), ...version.links.map(link => link.label)].join(' ').toLowerCase()
    return words.every(word => text.includes(word))
  })
}

export function botED2KFilesToTelegramRecords(files: BotED2KFile[], workTitle: string): TelegramFile[] {
  // 和频道入口共用 URL 校验、文件去重、季集歧义判断及版本分组。
  return telegramFiles(files.map(file => ({
    id: file.id, title: file.title || workTitle, text: '', postedAt: '', sourceUrl: '',
    channel: { id: 'bot', title: 'Telegram Bot' },
    links: [{ type: 'ed2k', url: file.url, file, metadata: file.metadata }],
  })))
}

export function mergeBotFiles(...lists: (BotED2KFile[] | undefined)[]) {
  const merged = new Map<string, BotED2KFile>()
  for (const files of lists) for (const file of files || []) merged.set(file.url, file)
  return [...merged.values()]
}

// files 只包含本次回调的结果，ed2kFiles 还包含此前各页已取得的文件。
export function botActionComplete(action: BotCallbackAction, response: BotResolveResult) {
  if (action.id !== response.id || action.kind !== response.kind || response.partial || !response.files?.length) return false
  return action.kind === 'ed2k_item' || (!response.warning && response.files.length >= (action.count || 1))
}

export function botED2KIncomplete(result: BotSearchResult, obtained: ReadonlySet<string>) {
  if (result.items?.some(item => item.kind === 'page' && item.title.includes('下一页'))) return true
  // 整页导出可覆盖当前页的补集候选，但不冒充单项回调的完成记录。
  const action = result.ed2kExport
  if (action && !action.expired) return !obtained.has(action.id)
  return !!result.ed2kActions?.some(item => !item.expired && !obtained.has(item.id))
}

export function mergeBotPage(previous: BotSearchResult, page: BotSearchResult): BotSearchResult {
  // 翻页返回累计结果，旧回调可能已从当前页消失。只保留其失效入口，不复用旧回调。
  const actions = new Map((previous.ed2kActions || []).map(action => [action.id, { ...action, expired: true }]))
  for (const action of page.ed2kActions || []) actions.set(action.id, { ...action, expired: !!action.expired })
  return {
    ...page,
    ed2kExport: page.ed2kExport || (previous.ed2kExport && { ...previous.ed2kExport, expired: true }),
    ed2kActions: [...actions.values()],
    ed2kFiles: mergeBotFiles(previous.ed2kFiles, page.ed2kFiles),
  }
}
