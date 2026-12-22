import type { TelegramRelayRule } from '../types/telegramRelay'

// 兼容没有归属字段的旧配置。
export function matchesRelayOwner(rule: TelegramRelayRule, ownerId?: number) {
  return !ownerId || !rule.ownerId || rule.ownerId === ownerId
}

export function relayRouteError(rules: readonly TelegramRelayRule[], draft: TelegramRelayRule, activeOwnerId?: number): string {
  const { sourceId, targetId } = draft
  if (!sourceId || !targetId) return ''
  if (sourceId === targetId) return '来源和目标不能是同一个频道。'

  // 停用的规则也保留在图中，编辑时用草稿替换原边。
  const edges = new Map<string, string[]>()
  const titles = new Map<string, string>()
  const ownerId = draft.ownerId || activeOwnerId
  const others = rules.filter(item => item.id !== draft.id && matchesRelayOwner(item, ownerId))
  for (const rule of [draft, ...others]) {
    const targets = edges.get(rule.sourceId) ?? []
    if (targets.includes(rule.targetId)) return '此来源与目标已有转发规则，请编辑原规则。'
    targets.push(rule.targetId)
    edges.set(rule.sourceId, targets)
    titles.set(rule.sourceId, rule.sourceTitle)
    titles.set(rule.targetId, rule.targetTitle)
  }

  // 从草稿来源开始遍历所有分支，缓存已完成节点的最长剩余跳数，避免把汇合误判成环。
  const depths = new Map<string, number>()
  const path: string[] = []
  let cycle = ''
  function depth(id: string): number {
    const known = depths.get(id)
    if (known !== undefined) return known
    const start = path.indexOf(id)
    if (start >= 0) {
      cycle = [...path.slice(start), id].map(peer => titles.get(peer) || peer).join(' → ')
      return 0
    }
    path.push(id)
    let longest = 0
    for (const target of edges.get(id) ?? []) longest = Math.max(longest, 1 + depth(target))
    path.pop()
    depths.set(id, longest)
    return longest
  }
  let longest = 0
  for (const id of edges.keys()) longest = Math.max(longest, depth(id))
  if (cycle) return `来源与目标形成转发循环（${cycle}）。`
  return longest > 5 ? '转发链路最多支持 5 级，请缩短链路。' : ''
}
