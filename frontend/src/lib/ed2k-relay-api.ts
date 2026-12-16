import { p115Request } from './p115-api'
import type { ED2KRelayJob, RelaySource } from '../types/ed2kRelay'

const path = 'ed2k-relay/jobs'
export const relayPageSize = 20

export function listRelayJobs(token: string, sourceModule: RelaySource | '', page: number, signal: AbortSignal) {
  const query = new URLSearchParams({ sourceModule, status: '', limit: String(relayPageSize), offset: String((page - 1) * relayPageSize) })
  return p115Request<{ jobs: ED2KRelayJob[]; hasMore: boolean }>(token, `${path}?${query}`, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
}

export function retryRelayJob(token: string, id: string, signal: AbortSignal) {
  return p115Request<{ job: ED2KRelayJob }>(token, `${path}/${encodeURIComponent(id)}/retry`, {
    method: 'POST', signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
}
