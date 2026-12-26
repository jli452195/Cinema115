import { p115Request } from './p115-api'
import type { ED2KRelayJob, RelayFilter } from '../types/ed2kRelay'

const path = 'ed2k-relay/jobs'
const relayPageSize = 5

export async function listRelayJobs(token: string, page: number, filter: RelayFilter, signal: AbortSignal) {
  const sourceModule = filter === 'attention' ? '' : filter
  const status = filter === 'attention' ? 'attention' : ''
  const query = new URLSearchParams({ sourceModule, status, limit: String(relayPageSize), offset: String((page - 1) * relayPageSize) })
  const result = await p115Request<{ jobs: ED2KRelayJob[]; hasMore: boolean }>(token, `${path}?${query}`, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
  if (!Array.isArray(result.jobs)) throw new Error('转存记录格式异常')
  const jobs = result.jobs.filter(job => (!sourceModule || job.sourceModule === sourceModule) && (!status || job.status === status))
  return { jobs, hasMore: result.hasMore }
}

export async function runRelayJobAction(token: string, id: string, sourceModule: string, action: 'retry' | 'dismiss', signal: AbortSignal) {
  const { job } = await p115Request<{ job: ED2KRelayJob }>(token, `${path}/${encodeURIComponent(id)}/${action}`, {
    method: 'POST', signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
  if (job?.id !== id || job.sourceModule !== sourceModule) throw new Error('操作回执与原任务不符')
  return job
}

export function deleteRelayJob(token: string, id: string, signal: AbortSignal) {
  return p115Request<void>(token, `${path}/${encodeURIComponent(id)}`, {
    method: 'DELETE', signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
}
