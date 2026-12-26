import { computed, ref } from 'vue'
import { tgtoDriveRequest } from '../lib/tgtodrive-api'
import type { RE0Resource } from '../types/nanshare'
import type { TgtoDriveSearchResult, TgtoDriveUnlockedLink } from '../types/tgtoDrive'
import { copyText } from '../utils/clipboard'
import { newShareRunID } from '../utils/shareGeneration'
import { normalize115Share } from '../utils/shareLink'
import { useShareSTRMRun } from './useShareSTRMRun'
import { useShareTransfer } from './useShareTransfer'
import { useToast } from './useToast'

export type DriveAction = 'copy' | 'transfer' | 'share'
interface Work { kind: 'movie' | 'tv'; tmdbId: string; title: string; originalTitle?: string; year?: string }

export function useTgtoDriveResources(token: string, work: Work, signal: AbortSignal) {
  const result = ref<TgtoDriveSearchResult>()
  const transfer = useShareTransfer(token, signal, { lazy: true })
  const strm = useShareSTRMRun(token, signal, { scope: 'tgtodrive' })
  const toast = useToast()
  const requestIDs = new Map<string, string>()
  let loadedTargets = false

  async function search(refresh: boolean, searchSignal: AbortSignal) {
    if (!loadedTargets) {
      loadedTargets = true
      void transfer.load()
    }
    const next = await tgtoDriveRequest<TgtoDriveSearchResult>(token, searchSignal, 'search', 'POST', {
      kind: work.kind, tmdbId: Number(work.tmdbId), title: work.title, originalTitle: work.originalTitle, year: work.year, refresh,
    })
    searchSignal.throwIfAborted()
    if (next.id === result.value?.id) next.links = { ...result.value.links, ...next.links }
    else requestIDs.clear()
    for (const item of next.items) {
      if (next.links?.[item.slug]?.shareUrl) item.is_unlocked = true
    }
    result.value = next
    // 恢复只追踪已有任务，不会调用取链函数。
    void strm.restore(next.items.map(item => resource(item, false)))
  }

  function link(item: RE0Resource) { return result.value?.links?.[item.slug]?.shareUrl }
  function unknownPrice(item: RE0Resource) { return !item.is_unlocked && item.unlock_points == null }
  function requiresPoints(item: RE0Resource) { return !item.is_unlocked && (item.unlock_points ?? 0) > 0 }
  async function resolve(item: RE0Resource, confirmPaid: boolean) {
    const current = result.value!
    const saved = link(item)
    if (saved) return saved
    if ((unknownPrice(item) || requiresPoints(item)) && !confirmPaid) throw new Error('请先确认解锁')
    // 同一搜索快照中，响应丢失后沿用原请求编号，避免重复扣分。
    const requestId = requestIDs.get(item.slug) ?? newShareRunID()
    requestIDs.set(item.slug, requestId)
    const receipt = await tgtoDriveRequest<TgtoDriveUnlockedLink & { slug: string; cached: boolean }>(token, signal, 'unlock', 'POST', {
      searchId: current.id, slug: item.slug, requestId, expectedPoints: item.unlock_points ?? undefined, confirmPaid,
    })
    if (receipt.slug !== item.slug || !normalize115Share(receipt.shareUrl)) throw new Error('未返回有效的 115 分享链接，请刷新搜索核对解锁状态')
    current.links ??= {}
    current.links[item.slug] = receipt
    item.is_unlocked = true
    return receipt.shareUrl
  }

  function resource(item: RE0Resource, confirmPaid: boolean) {
    return {
      id: item.slug, identity: `tgtodrive/${work.kind}/${work.tmdbId}/${item.slug}`,
      description: item.remark || item.name || work.title,
      load: async () => [{ url: await resolve(item, confirmPaid) }],
    }
  }
  const linkIDs = computed(() => Object.entries(result.value?.links ?? {}).map(([slug, link]) =>
    [slug, transfer.linkID({ url: link.shareUrl })] as const))
  const transferStatuses = computed(() => Object.fromEntries(linkIDs.value.map(([slug, id]) => [slug, transfer.status(id)])))
  function transferLabel(item: RE0Resource) {
    const status = transferStatuses.value[item.slug]
    return status ? { pending: '转存中…', success: '已转存', uncertain: '待核对', failed: '重试转存' }[status.state] : '转存到 115'
  }
  function canTransfer(item: RE0Resource) {
    const status = transferStatuses.value[item.slug]
    return !!transfer.target.value && (!status || status.state === 'failed')
  }
  async function execute(item: RE0Resource, action: DriveAction, confirmPaid: boolean) {
    if (action === 'share') {
      // 原生流程先校验已保存的 STRM 配置，再调用资源的取链函数。
      await strm.submit(resource(item, confirmPaid))
    } else if (action === 'transfer') {
      if (!canTransfer(item)) return
      const target = { ...transfer.target.value! }
      const url = await resolve(item, confirmPaid)
      await transfer.submit({ url }, target)
    } else {
      const url = await resolve(item, confirmPaid)
      try {
        await copyText(url)
        toast.success('已复制 115 分享链接', { title: '复制成功', key: 're0-copy:' + item.slug })
      } catch {
        // 剪贴板受限时直接通过通知提供可选中链接，不撑开列表卡片。
        toast.warning(url, { title: '自动复制失败，可手动复制链接', duration: 0, key: 're0-copy-fallback:' + item.slug })
      }
    }
  }
  return { result, search, link, transfer, transferLabel, canTransfer, transferStatuses, strm, unknownPrice, requiresPoints, execute }
}
