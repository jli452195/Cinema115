export type RelayStatus = 'queued' | 'running' | 'completed' | 'attention' | 'failed' | 'cancelled'
export type RelaySourceModule = '' | 'cloud_download' | 'ed2k_share' | 'ed2k_strm'
export type RelayFilter = RelaySourceModule | 'attention'
export type RelayAction = 'retry' | 'cleanup' | 'dismiss' | 'delete' | 'unlock'

export interface ED2KRelayBlocker {
  jobId: string
  sourceModule: string
  name: string
  primaryTargetPath: string
  executorAccountName?: string
  message: string
  canDismiss: boolean
}

export interface ED2KRelayJob {
  id: string
  sourceModule: string
  name: string
  size: number
  primaryTargetPath: string
  status: RelayStatus
  stage?: string
  executorKind?: string
  executorAccountName?: string
  blocker?: ED2KRelayBlocker
  message: string
  cleanupState: string
  cleanupMessage: string
  canRetryCleanup?: boolean
  canDelete?: boolean
}

export interface CloudDownloadReceipt {
  accepted: boolean
  relayed?: boolean
  relayJobId?: string
  job?: ED2KRelayJob
}
