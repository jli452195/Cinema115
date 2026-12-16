import { ed2kRequestID } from '../utils/ed2kSTRM'
import { sha256 } from 'js-sha256'
import type { CloudDownloadTargetSnapshot } from './cloud-download'

// 只在页面内保存摘要。整批按原始顺序复用编号，拆分或换序后不能把待核对项当作新请求。
export function createCloudSubmissionHistory() {
  const pending = new Map<string, { id: string; resources: Set<string> }>()
  return (target: CloudDownloadTargetSnapshot, urls: string[]) => {
    const scope = [target.accountId, target.targetCID]
    const key = sha256(JSON.stringify([...scope, urls]))
    const resources = urls.map(url => {
      const ed2k = /^ed2k:\/\/\|file\|[^|]+\|\d+\|([a-f\d]{32})\|/i.exec(url)
      return sha256(JSON.stringify([...scope, ed2k?.[1]?.toLowerCase() || magnetKey(url) || url]))
    })
    const previous = pending.get(key)
    const previouslyUnknown = resources.flatMap((resource, i) => previous?.resources.has(resource) ? [i] : [])
    const id = previous?.id ?? ed2kRequestID()
    const blocked = new Set<number>()
    for (const [other, record] of pending) {
      if (other === key) continue
      resources.forEach((resource, i) => {
        if (record.resources.has(resource)) blocked.add(i)
      })
    }
    function finish(unknown: number[] = []) {
      pending.delete(key)
      if (!unknown.length) return
      pending.set(key, { id, resources: new Set(unknown.map(i => resources[i]!)) })
      if (pending.size > 16) pending.delete(pending.keys().next().value!)
    }
    return { id, blocked, previouslyUnknown, finish }
  }
}

export interface CloudBatchEvent {
  type: 'ready' | 'start' | 'result' | 'done'
  index: number
  total: number
  accepted?: boolean
  relayed?: boolean
  relayJobId?: string
  outcomeUncertain?: boolean
  error?: string
  stopped?: boolean
}

export function trackCloudBatch(total: number, previouslyUnknown: number[] = []) {
  const active = new Set<number>()
  const completed = new Set<number>()
  // 重放在前一组提前停止时，后续未处理项的原回执仍然未知。
  const uncertain = new Set(previouslyUnknown)
  let done = false

  function accept(event: CloudBatchEvent) {
    if (event.total !== total) throw new Error('批量提交回执数量异常')
    if (done) throw new Error('批量提交回执顺序异常')
    if (event.type === 'ready') return
    if (event.type === 'done') {
      if (active.size || (!event.stopped && completed.size !== total)) throw new Error('批量提交缺少资源回执')
      done = true
      return
    }
    if (event.index < 0 || event.index >= total || completed.has(event.index)) throw new Error('批量提交回执编号异常')
    if (event.type === 'start') {
      if (active.has(event.index)) throw new Error('批量提交回执顺序异常')
      active.add(event.index)
      return
    }
    if (!active.delete(event.index)) throw new Error('批量提交回执顺序异常')
    // 服务端会省略 false 字段，只有明确的失败信息才能证明拒绝受理。
    const rejected = typeof event.error === 'string' && !!event.error.trim()
    if (event.outcomeUncertain || (event.accepted !== true && !rejected)) uncertain.add(event.index)
    else uncertain.delete(event.index)
    completed.add(event.index)
  }

  function unknownIndexes() {
    const indexes = new Set(uncertain)
    if (!done) for (let i = 0; i < total; i++) if (!completed.has(i)) indexes.add(i)
    return [...indexes]
  }
  return { accept, completed, uncertain, unknownIndexes, get done() { return done } }
}

export function magnetKey(raw: string): string {
  try {
    if (!/^magnet:\?xt=urn:btih:/i.test(raw.trim())) return ''
    const xt = new URL(raw.trim()).searchParams.get('xt') || ''
    if (!/^urn:btih:/i.test(xt)) return ''
    const hash = xt.replace(/^urn:btih:/i, '')
    if (/^[a-f\d]{40}$/i.test(hash)) return hash.toLowerCase()
    if (!/^[a-z2-7]{32}$/i.test(hash)) return ''
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
    let bits = 0, value = 0, hex = ''
    for (const char of hash.toUpperCase()) {
      value = (value << 5) | alphabet.indexOf(char)
      bits += 5
      if (bits >= 8) { bits -= 8; hex += ((value >>> bits) & 255).toString(16).padStart(2, '0') }
    }
    return hex
  } catch { return '' }
}

export async function submitCloudBatch(token: string, target: { profileId: string; accountId: string; targetCID: string }, urls: string[], signal: AbortSignal, onEvent: (event: CloudBatchEvent) => void, requestId = ed2kRequestID()): Promise<void> {
  const response = await fetch('/api/admin/p115/cloud-download/tasks/batch', {
    method: 'POST', cache: 'no-store', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ profileId: target.profileId, accountId: target.accountId, targetCID: target.targetCID, urls, requestId }), signal,
  })
  await readCloudBatch(response, onEvent)
}

// 处理数据块边界并要求最终回执，断流后未确认的资源不能直接作为安全重试候选。
export async function readCloudBatch(response: Response, onEvent: (event: CloudBatchEvent) => void): Promise<void> {
  if (!response.ok) {
    const data = await response.json().catch(() => null)
    const rejectedBeforeStart = [400, 401, 403, 404, 409, 413, 422].includes(response.status)
      && typeof data?.error === 'string' && !!data.error.trim() && !data.outcomeUncertain && data.accepted !== true
    throw Object.assign(new Error(data?.error || `批量提交失败（HTTP ${response.status}）`), {
      beforeStart: rejectedBeforeStart,
      status: response.status,
      code: data?.code,
      responseData: data,
    })
  }
  if (!response.body || !response.headers.get('Content-Type')?.includes('application/x-ndjson')) throw new Error('批量提交未返回完整回执，请先核对 115 云下载')
  const reader = response.body.getReader(), decoder = new TextDecoder()
  let pending = '', done = false
  const consume = (line: string) => {
    if (!line.trim()) return
    const event = JSON.parse(line) as CloudBatchEvent
    if (!['ready', 'start', 'result', 'done'].includes(event.type) || !Number.isSafeInteger(event.total) || (['start', 'result'].includes(event.type) && !Number.isInteger(event.index)) || event.total < 1) throw new Error('批量提交回执格式异常，请核对 115 云下载')
    if (event.type === 'done') done = true
    onEvent(event)
  }
  try {
    while (true) {
      const chunk = await reader.read()
      pending += decoder.decode(chunk.value, { stream: !chunk.done })
      let newline: number
      while ((newline = pending.indexOf('\n')) !== -1) {
        consume(pending.slice(0, newline)); pending = pending.slice(newline + 1)
      }
      if (pending.length > 65536) throw new Error('批量提交回执过长')
      if (chunk.done) break
    }
    consume(pending)
    if (!done) throw new Error('批量提交连接中断，请核对已发送资源的结果')
  } finally { await reader.cancel().catch(() => {}); reader.releaseLock() }
}
