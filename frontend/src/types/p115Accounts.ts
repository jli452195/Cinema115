export type P115RecycleCleanStatus = '' | 'ok' | 'password_required' | 'invalid_login' | 'error'

export interface P115RecycleCleanView {
  revision?: number
  timezone?: string
  enabled: boolean
  cron?: string
  passwordSet: boolean
  nextRunAt?: string
  lastRunAt?: string
  lastStatus?: P115RecycleCleanStatus
  lastMessage?: string
  paused?: boolean
}

export type P115RecycleCleanSettings = {
  revision: number
  recycleRevision: number
  enabled: boolean
  cron: string
} & ({ password?: string; clearPassword?: never } | { password?: never; clearPassword: true })

export interface P115Account {
  recycleClean?: P115RecycleCleanView
  ed2kRelayEnabled?: boolean
  ed2kRelayCleanupAttention?: number
  ed2kRelayEligible?: boolean
  ed2kRelayHint?: string
  ed2kRelayQuota?: { known?: boolean; surplus?: number; total?: number; checkedAt?: number; coolingUntil?: number }
  pool?: { state: string; mode: string; sessions: number; retryAt?: number; checkedAt?: number }
  summary?: {
    vip: '' | 'vip' | 'normal'
    spaceKnown: boolean
    remainingBytes: number
    totalBytes?: number
    offlineQuotaKnown?: boolean
    offlineQuotaSurplus?: number
    offlineQuotaTotal?: number
    offlineQuotaCheckedAt?: number
    checkedAt: string
    loginCheckedAt?: string
    loginState?: 'ready' | 'invalid' | 'unavailable'
  }
  loginClient?: string
  id: string; name: string; uid: string; primary: boolean; configured: boolean; revision: number; playbackParentCid?: string }

export interface P115Membership {
  vip?: 'vip' | 'normal'
  vipCheckedAt?: string
}

export interface PersonalDriveStatus extends P115Membership {
  userId: string
  username: string
  driveStatus: { state: string; message: string; checkedAt?: string }
}

export function p115MembershipLabel(vip: P115Membership['vip']) {
  if (vip === 'vip') return '115 VIP'
  if (vip === 'normal') return '非 VIP'
  return '会员状态未知'
}
