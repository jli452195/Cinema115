import type { EmbyLibraryAccess } from './memberPlayback'
import { embyRequest } from './emby'
import { changedEmbySettings } from '../lib/emby-settings'

export type SecondaryDefaultSource = 'primary' | 'assigned' | 'deny'
export interface SecondaryServer {
  serverId: string
  name: string
}
interface SecondarySettings {
  url: string
  proxyEnabled: boolean
  proxyPort: number
  allowDownload: boolean
  directLinkCacheMinutes: number
  defaultSource: SecondaryDefaultSource
  refreshAfterOrganize: boolean
  refreshPathMappings: string
}
export interface SecondaryEmbyView extends SecondaryServer, SecondarySettings {
  id: string
  hasApiKey: boolean
  serverName: string
  listening: boolean
  error: string
  bindingCount: number
  createdAt: number
  updatedAt: number
}
export interface SecondaryDraft extends SecondarySettings {
  name: string
  apiKey: string
}
export interface SecondaryEmbyUser {
  libraryAccess?: EmbyLibraryAccess
  embyUserId: string
  embyName: string
  administrator: boolean
  disabled: boolean
  boundToMemberId?: string
  boundToMemberName?: string
  bindableAsSecondary: boolean
}
export interface SecondaryIdentity {
  serverId: string
  serverName: string
  version?: string
}
interface SecondaryList { secondaries: SecondaryEmbyView[] }
export function bindingServers(servers: SecondaryServer[]) {
  return [{ label: '主 Emby', value: '' }, ...servers.map(s => ({ label: s.name, value: s.serverId }))]
}
function path(id: string) {
  return 'secondaries/' + encodeURIComponent(id)
}
export function secondaryEmby(token: string, signal: AbortSignal) {
  return {
    list: (): Promise<SecondaryList> => embyRequest(token, 'secondaries', signal),
    test: (id: string | undefined, { url, apiKey }: SecondaryDraft): Promise<SecondaryIdentity> =>
      embyRequest(token, 'secondaries/test', signal, { id, url, apiKey: apiKey || undefined }),
    save(id: string | undefined, draft: SecondaryDraft, initial: SecondaryDraft): Promise<SecondaryList & { secondary: SecondaryEmbyView }> {
      if (!id) return embyRequest(token, 'secondaries', signal, draft)
      // 仅显式重新应用时没有差异，此时只重发监听配置。
      const changes = changedEmbySettings(initial, draft)
      const body = Object.keys(changes).length ? changes : { proxyEnabled: draft.proxyEnabled, proxyPort: draft.proxyPort }
      return embyRequest(token, path(id), signal, body, 'PATCH')
    },
    remove: (id: string): Promise<SecondaryList> => embyRequest(token, path(id), signal, undefined, 'DELETE'),
    clearLinks: (id: string): Promise<Partial<SecondaryList>> => embyRequest(token, path(id) + '/direct-links', signal, undefined, 'DELETE'),
    users: (id: string): Promise<SecondaryIdentity & { users: SecondaryEmbyUser[] }> => embyRequest(token, path(id) + '/users', signal),
  }
}
