import type { RE0Resource } from './nanshare'

export type RE0Provider = 'NanShare' | 'TgtoDrive'
export interface TgtoDriveConfigView {
  configured: boolean
  authMode: 'password' | 'token'
  autoLogin: boolean
  baseUrl: string
  username: string
  hasToken: boolean
  checkedAt: string
  session: { ok: boolean; message: string }
  re0: { ok: boolean; message: string; nickname?: string; username?: string; points?: number | null; checkedInToday?: boolean }
}
export interface TgtoDriveUnlockedLink { shareUrl: string; unlockedAt: string }
export interface TgtoDriveSearchResult {
  id: string
  items: RE0Resource[]
  links?: Record<string, TgtoDriveUnlockedLink>
  re0Points?: number | null
  expiresAt: string
}
