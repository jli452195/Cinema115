import type { P115Account } from './p115Accounts'

export interface DynamicPoolSettings {
  ed2kRelayMode?: 'prefer_pool' | 'pool_only' | 'primary_only' | ''
  maxSessions: number
  maxAttempts: number
  budgetSeconds: number
  leaseMinutes: number
  cooldownSeconds: number
  uidIntervalMs: number
  globalIntervalMs: number
  notificationBotId: string
}

export interface DynamicPoolSnapshot {
  settings: DynamicPoolSettings
  accounts: P115Account[]
}

export const poolHealthLabel = (state?: string) => ({
  ready: '正常', pending: '等待复查', unknown: '待检查', unconfigured: '待配置',
  invalid_credentials: '登录失效', invalid_directory: '目录失效', cooldown: '暂时不可用', throttled: '115 限流',
}[state || 'unknown'] || '待检查')
