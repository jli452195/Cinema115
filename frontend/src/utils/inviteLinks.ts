export function inviteOrigin(value: string): string {
  const raw = value.trim()
  // 先拒绝会被 URL 解析器自动折叠的路径、空查询和反斜杠。
  if (!/^https?:\/\/[^/?#@\\\s]+\/?$/i.test(raw)) return ''
  try {
    const url = new URL(raw)
    if (!url.hostname || url.username || url.password || url.search || url.hash || url.pathname !== '/') return ''
    return url.origin
  } catch { return '' }
}

export function isLocalInviteOrigin(origin: string): boolean {
  const host = new URL(origin).hostname
  if (host.startsWith('[')) return /^\[(?:::1?|f[cd][\da-f]{2}:.*|fe[89ab][\da-f]:.*)\]$/i.test(host)
  if (!host.includes('.') || /\.(?:localhost|local|lan|home\.arpa)\.?$/.test(host)) return true
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(host)) return false
  const [a, b] = host.split('.').map(Number)
  return a === 0 || a === 10 || a === 127 || (a === 169 && b === 254) ||
    (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168)
}
