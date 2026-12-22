export type MemberEmbyState = 'active' | 'disabled' | 'missing' | 'deleted' | 'other_server' | 'unknown'
export function memberEmbyLabel(state?: MemberEmbyState) {
 return ({ active: '正常', disabled: 'Emby 已停用', missing: 'Emby 中未找到，待核实', deleted: 'Emby 已删除', other_server: '属于其他 Emby 服务', unknown: 'Emby 状态暂不可用' })[state || 'unknown']
}
export function memberNeedsReview(member: MemberPlayback) {
 return ['missing', 'deleted', 'other_server'].includes(member.embyState || '')
}
export interface MemberEmbyBinding {
  serverName?: string
  isSecondary?: boolean
  serverId: string
  embyUserId: string
  memberId: string
  embyUrl?: string
  embyName: string
  loginAllowed: boolean
  createdAt: number
  updatedAt: number
}
export interface MemberPlayback {
 hasPersonalDrive?: boolean
 bindableAsSecondary?: boolean
 serverId?: string
 bindings?: MemberEmbyBinding[]
 boundToMemberId?: string
 boundToMemberName?: string
 bindingLoginAllowed?: boolean
 proxyPlaybackDisabled?: boolean; proxyPlaybackRevision?: number
 provisioned?: boolean
 embyState?: MemberEmbyState; embyCheckedAt?: string
	childUsed?: number
 playbackOnly?: boolean; ownerUserId?: string; ownerName?: string; childLimit?: number; childPaused?: boolean; childDisabled?: boolean; childRevoked?: boolean
 imageTag?: string
 pendingAccountId?: string; pendingDirectoryStarted?: boolean
	allowPersonalSwitch?: boolean
  userId: string; username: string; disabled: boolean; administrator?: boolean; embyId: string; embyName: string; embyUrl: string
  source: string; accountId: string; playbackAllowed?: boolean; downloadAllowed?: boolean; stage: string; message: string
  driveStatus?: { state: string; message: string; checkedAt?: string }
  createdByCinema?: boolean; directoryStarted: boolean; directoryId: string; suspended?: boolean; checkedAt?: string; checkError?: string
  personalDrive?: { uid: string; connected: boolean; directoryId: string }
}
export interface MemberSettings { enabled: boolean; libraryIds: string[]; allowDownload: boolean }
export interface MemberDeleteTarget {
  key: string; userId: string; embyId: string; name: string; ownerId?: string; completed: boolean; remoteDeleted: boolean
}
export interface MemberDeletePreview {
  key: string; name: string; fingerprint: string; targets: MemberDeleteTarget[]
  children: number; bindings?: number; personalDrives?: number; sessions?: number; embyStates?: Record<string, MemberEmbyState>
}
export interface MemberProxyPlaybackState {
 userId: string; enabled: boolean; revision: number
}
export interface ForeignEmbyServerItem {
  bindings?: number
  serverId: string
  embyUrl: string
  members: number
  children: number
  personalDrives: number
  incomplete: number
  invites: number
}
export interface ForeignEmbyServerSummary {
  totalBindings?: number
  currentServerId: string
  currentUrl: string
  hasForeign: boolean
  totalMembers: number
  totalChildren: number
  totalPersonalDrives: number
  totalIncomplete: number
  totalInvites: number
  servers: ForeignEmbyServerItem[]
}
interface ForeignEmbyArchiveResult {
  archived: Omit<ForeignEmbyServerItem, 'serverId' | 'embyUrl'>
  settings: MemberSettings
  foreignServer: ForeignEmbyServerSummary
}
export function getForeignEmbyServer(token: string, signal: AbortSignal): Promise<ForeignEmbyServerSummary> {
  return request(token, signal, '/api/admin/members/foreign-server')
}
export function archiveForeignEmbyServer(token: string, signal: AbortSignal, confirmServerId: string): Promise<ForeignEmbyArchiveResult> {
  return request(token, signal, '/api/admin/members/foreign-server/archive', { confirmServerId })
}
export function memberRequest(token: string, signal: AbortSignal, path = '', body?: object) {
  return request(token, signal, `/api/admin/member-playback${path}`, body)
}
export type BindingChange =
  | { method: 'PATCH'; binding: MemberEmbyBinding; loginAllowed: boolean }
  | { method: 'DELETE'; binding: MemberEmbyBinding }
export interface MemberBindingResult {
  binding?: MemberEmbyBinding
  members: MemberPlayback[]
  settings: MemberSettings
}
export function bindingPath(binding: MemberEmbyBinding) {
  return `/bindings/${encodeURIComponent(binding.serverId)}/${encodeURIComponent(binding.embyUserId)}`
}
export function isSecondaryBinding(binding: MemberEmbyBinding) {
  return Boolean(binding.isSecondary || binding.serverName)
}
export function changeMemberBinding(token: string, signal: AbortSignal, memberId: string,
  change: BindingChange | { method: 'POST'; serverId?: string; embyUserId: string; confirmPersonalShare: boolean }): Promise<MemberBindingResult> {
  const base = `/api/admin/members/${encodeURIComponent(memberId)}`
  if (change.method === 'POST') {
    const { embyUserId, confirmPersonalShare, serverId } = change
    return request(token, signal, base + '/bindings', { serverId, embyUserId, loginAllowed: false, confirmPersonalShare })
  }
  // 管理员只能撤销登录许可，授权必须由主成员本人完成。
  if (change.method === 'PATCH' && change.loginAllowed) throw new Error('仅主成员本人可开启关联登录。')
  if (change.method === 'PATCH' && isSecondaryBinding(change.binding)) throw new Error('副 Emby 仅支持播放。')
  return request(token, signal, base + bindingPath(change.binding), change.method === 'PATCH' ? { loginAllowed: false } : undefined, change.method)
}
async function request(token: string, signal: AbortSignal, url: string, body?: object, method = body ? 'POST' : 'GET') {
  const response = await fetch(url, { method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, signal: AbortSignal.any([signal, AbortSignal.timeout(95000)]), body: body ? JSON.stringify(body) : undefined })
  const data = await response.json().catch(() => null)
  if (!response.ok || !data) throw new Error(data?.error || '播放管理操作失败')
  return data
}
export function memberStage(member: MemberPlayback) {
 if (member.childRevoked) return '共享已撤销'
 if (member.childDisabled) return '子账号已停用'
 if (member.childPaused) return '共享已暂停'
 if (member.suspended) return '个人网盘已解绑'
 if (member.source === 'personal' && !member.personalDrive?.connected) return '个人网盘未绑定'
 if (member.checkError) return '检查未通过'
 if (!member.checkedAt) return '尚未检查'
 return member.stage === 'ready' ? '最近检查通过' : '网盘待就绪'
}
