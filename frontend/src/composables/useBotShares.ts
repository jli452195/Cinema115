import { computed, ref, type ComputedRef } from 'vue'
import type { BotResourceVersion, BotSearchResult, BotVersionLink } from '../types/telegramUser'
import { telegramUserRequest } from '../types/telegramUser'
import { botVersionDetails, filterBotVersions } from '../utils/botSearch'
import { copyText } from '../utils/clipboard'
import { normalize115Share } from '../utils/shareLink'
import { useShareSTRMRun, type ShareSTRMResource } from './useShareSTRMRun'
import { useToast } from './useToast'

export function useBotShares(options: {
  token: string; scope: string; signal: AbortSignal
  versions: ComputedRef<BotResourceVersion[]>
  query: () => string
  beforeLoad: () => Promise<void>
  showError: (error: unknown) => string
}) {
  const { token, scope, signal } = options
  const toast = useToast()
  const runs = useShareSTRMRun(token, signal, { scope, beforeLoad: options.beforeLoad })
  const selected = ref(new Map<string, string>())
  const resolved = ref(new Map<string, BotVersionLink[]>())
  const pending = ref(new Map<string, Promise<string>>())
  const busy = computed(() => runs.preparing.value > 0 || !!pending.value.size)
  let queue: Promise<unknown> = Promise.resolve()

  // 每次操作只取点击时的子链接。多个入口复用同一次请求，避免 Bot 回复错配。
  function resolveLink(link: BotVersionLink): Promise<string> {
    if (link.url) return Promise.resolve(link.url)
    const cached = resolved.value.get(link.id)
    if (cached?.length === 1) return Promise.resolve(cached[0]!.url!)
    const existing = pending.value.get(link.id)
    if (existing) return existing
    const task = queue.then(async () => {
      await options.beforeLoad()
      signal.throwIfAborted()
      const result = await telegramUserRequest<BotSearchResult>(token, 'select', signal, { id: link.id })
      signal.throwIfAborted()
      const urls = [...new Set((result.links || []).map(normalize115Share).filter(Boolean))]
      if (!urls.length) throw new Error('该资源没有返回可打开的 115 分享链接')
      const links = urls.map((url, index) => urls.length === 1 ? { ...link, url } : {
        id: link.id + '/' + index, label: link.label + ' ' + (index + 1), url,
      })
      resolved.value.set(link.id, links)
      if (urls.length > 1) throw new Error('该条目包含多个分享，请选择链接后再操作')
      return urls[0]!
    }).catch(error => {
      if (!signal.aborted) options.showError(error)
      throw error
    }).finally(() => pending.value.delete(link.id))
    pending.value.set(link.id, task)
    queue = task.catch(() => {})
    return task
  }

  function resource(version: BotResourceVersion, links: BotVersionLink[], all = false): ShareSTRMResource {
    const first = links[0]!
    const id = all ? JSON.stringify([version.id, ...links.map(link => link.id)]) : first.id
    const identity = scope + '/item/' + id
    const title = version.title || version.groupTitle
    return {
      id, identity,
      description: ['Bot', title, version.size && !title.includes(version.size) ? version.size : '',
        all ? '全部 ' + links.length + ' 个链接' : version.links.length > 1 ? first.label : ''].filter(Boolean).join(' · '),
      load: async () => {
        const loaded = []
        for (const link of links) loaded.push({ url: await resolveLink(link) })
        return loaded
      },
    }
  }

  const cards = computed(() => filterBotVersions(options.versions.value, options.query()).map(version => {
    const links = version.links.flatMap(link => resolved.value.get(link.id) || [link])
    const active = links.find(link => link.id === selected.value.get(version.id)) || links[0]!
    return {
      version, active, ...botVersionDetails(version),
      choices: links.map(link => ({ value: link.id, label: link.label })),
      single: resource(version, [active]),
      all: links.length > 1 ? resource(version, links, true) : undefined,
    }
  }))

  async function open(link: BotVersionLink) {
    const tab = window.open('about:blank', '_blank')
    if (tab) tab.opener = null
    try {
      const url = await resolveLink(link)
      if (tab && !tab.closed) tab.location.replace(url)
      else toast.warning('浏览器拦截了新窗口，请复制分享链接')
    } catch (error) {
      tab?.close()
      if (!signal.aborted) toast.error(options.showError(error))
    }
  }

  async function copy(link: BotVersionLink) {
    try {
      await copyText(await resolveLink(link))
      toast.success('已复制 115 分享链接')
    } catch (error) {
      if (!signal.aborted) toast.error(options.showError(error))
    }
  }

  function restore() {
    const resources = options.versions.value.flatMap(version => {
      const items = version.links.map(link => resource(version, [link]))
      if (version.links.length > 1) items.push(resource(version, version.links, true))
      return items
    })
    return runs.restore(resources)
  }
  function reset() {
    selected.value.clear()
    resolved.value.clear()
  }
  return { runs, cards, selected, pending, busy, restore, reset, open, copy }
}
