import { bindingPath, isSecondaryBinding, type EmbyLibraryAccess, type MemberPlayback } from '../types/memberPlayback'

export function librarySummary(access?: EmbyLibraryAccess) {
  if (!access?.known) return '媒体库待核实'
  if (access.all) return '全部媒体库'
  return access.libraries?.map(library => library.name).join('、') || '未授权媒体库'
}

export function accountSummary(member: MemberPlayback) {
  const bindings = member.bindings || []
  if (!bindings.length) return {
    title: member.administrator ? '全部媒体库' : librarySummary(member.libraryAccess),
    detail: '主服 · 1 个账号',
  }
  const secondary = bindings.filter(isSecondaryBinding).length
  return {
    title: [member.embyName, ...bindings.map(binding => binding.embyName)].join('、'),
    detail: `主服 ${bindings.length + 1 - secondary} 个` + (secondary ? ` · 副服 ${secondary} 个` : ''),
  }
}

export function matchesMember(member: MemberPlayback, term: string) {
  if (!term) return true
  const contains = (value?: string) => value?.toLowerCase().includes(term)
  const matchesLibrary = (access?: EmbyLibraryAccess) => (access?.all && contains('全部媒体库')) ||
    access?.libraries?.some(library => contains(library.name))
  return [member.embyName, member.embyId, member.note, member.ownerName, member.boundToMemberName].some(contains)
    || (member.administrator && contains('全部媒体库')) || matchesLibrary(member.libraryAccess)
    || member.bindings?.some(b => [b.embyName, b.embyUserId, b.note, b.serverName].some(contains) || matchesLibrary(b.libraryAccess))
}

// 同服关联账号的停用、失联等异常随主成员展示，不再单独占一行。
export function attentionOwners(members: MemberPlayback[]) {
  const owners = new Set<string>()
  for (const m of members) {
    const state = m.driveStatus?.state ?? m.stage
    if (m.embyState !== 'active' || m.disabled || m.childPaused || m.childDisabled || m.childRevoked ||
      (state ? state !== 'ready' : !m.boundToMemberId)) {
      owners.add(m.boundToMemberId || m.userId)
    }
  }
  return owners
}

// 只按显式归属收拢。某些目录快照只在同服账号本身带回媒体库摘要。
export function groupDirectory(members: MemberPlayback[]) {
  const owners = new Map(members.filter(m => !m.boundToMemberId).map(m => [m.userId, m]))
  const aliases = new Map<string, MemberPlayback[]>()
  for (const member of members) {
    const id = member.boundToMemberId
    if (!id || !owners.has(id)) continue
    const group = aliases.get(id) || []
    group.push(member)
    aliases.set(id, group)
  }
  return members.filter(m => !m.boundToMemberId || !owners.has(m.boundToMemberId)).map(owner => {
    const group = aliases.get(owner.userId)
    if (!group) return owner
    const bindings = [...(owner.bindings || [])]
    for (const alias of group) {
      const serverId = alias.serverId || owner.serverId
      const index = bindings.findIndex(b => !isSecondaryBinding(b) && b.embyUserId === alias.embyId && (!serverId || b.serverId === serverId))
      if (index >= 0) {
        const binding = bindings[index]
        bindings[index] = { ...binding, libraryAccess: binding.libraryAccess ?? alias.libraryAccess }
      } else if (serverId && alias.embyId) {
        bindings.push({ memberId: owner.userId, serverId, embyUserId: alias.embyId, embyName: alias.embyName,
          libraryAccess: alias.libraryAccess, loginAllowed: !!alias.bindingLoginAllowed, createdAt: 0, updatedAt: 0 })
      }
    }
    return { ...owner, bindings }
  })
}

// 写入接口只返回本地快照。资格、来源和授权摘要以新快照为准，缺失的摘要由目录刷新补齐。
export function withDirectoryState(next: MemberPlayback, previous?: MemberPlayback) {
  if (!previous || next.embyState || previous.serverId !== next.serverId || previous.embyId !== next.embyId) return next
  const names = new Map(previous.bindings?.filter(isSecondaryBinding).map(b => [bindingPath(b), b.embyName]))
  return {
    ...next,
    embyState: previous.embyState, embyCheckedAt: previous.embyCheckedAt,
    disabled: previous.disabled, imageTag: previous.imageTag, administrator: previous.administrator,
    playbackAllowed: previous.playbackAllowed, downloadAllowed: previous.downloadAllowed,
    childUsed: next.childUsed ?? previous.childUsed,
    // 本地关联名可能落后于副服实时目录，按完整身份保留已核验的名称。
    bindings: next.bindings?.map(b => {
      const name = names.get(bindingPath(b))
      return name && !b.libraryAccess ? { ...b, embyName: name } : b
    }),
  }
}
