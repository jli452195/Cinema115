import type { P115Account, P115RecycleCleanView, PersonalDriveStatus } from '../types/p115Accounts'

export function recycleCleanIssue(view?: P115RecycleCleanView) {
  if (view?.lastStatus === 'password_required') return '需核对安全密码'
  if (view?.lastStatus === 'invalid_login') return '登录已失效'
  if (view?.lastStatus === 'error') return '上次清空失败'
  return view?.paused ? '已暂停自动执行' : ''
}

export function spaceText(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let unit = 0
  while (bytes >= 1024 && unit < units.length - 1) { bytes /= 1024; unit++ }
  return `${bytes.toLocaleString('zh-CN', { maximumFractionDigits: 2 })} ${units[unit]}`
}

export function checkTime(value?: string | number) {
  if (!value) return '尚未检测'
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return '时间未知'
  return date.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
}

export function driveGroup(drive: PersonalDriveStatus) {
  const state = drive.driveStatus.state
  if (state === 'ready') return 'ready'
  return !state || state === 'pending' || state === 'unknown' ? 'pending' : 'issue'
}

export function poolGroup(account: P115Account) {
  if (account.pool?.mode && account.pool.mode !== 'enabled') return 'stopped'
  if (!account.configured || !account.uid || !account.playbackParentCid) return 'issue'
  const state = account.pool?.state
  if (state === 'ready') return 'ready'
  return !state || state === 'pending' || state === 'unknown' ? 'pending' : 'issue'
}

// 同一 UID 的多个配置共享占用。停止分配和冷却中的 UID 仍可能保有会话，但不贡献空位。
export function poolCapacity(accounts: P115Account[], limit: number) {
  const uids = new Map<string, { sessions: number; ready: boolean; count: number }>()
  let issues = 0, pending = false
  for (const account of accounts) {
    if (account.primary) continue
    const group = poolGroup(account)
    if (group === 'issue') issues++
    if (group === 'pending') pending = true
    if (!account.uid) continue
    const uid = uids.get(account.uid) ?? { sessions: 0, ready: false, count: 0 }
    uid.count++
    uid.sessions = Math.max(uid.sessions, account.pool?.sessions ?? 0)
    uid.ready ||= group === 'ready'
    uids.set(account.uid, uid)
  }
  let available = 0, ready = false
  for (const uid of uids.values()) {
    if (!uid.ready) continue
    ready = true
    available += Math.max(0, limit - uid.sessions)
  }
  return { uids, issues, available, ready, pending }
}
