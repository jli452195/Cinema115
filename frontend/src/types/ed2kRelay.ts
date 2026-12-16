export type RelaySource = 'cloud_download' | 'ed2k_share' | 'ed2k_strm'
export type RelayStatus = 'queued' | 'running' | 'completed' | 'attention' | 'failed' | 'cancelled'

export interface ED2KRelayJob {
  id: string
  sourceModule: RelaySource
  name: string
  size: number
  primaryTargetPath: string
  status: RelayStatus
  stage: string
  message: string
  executorKind: '' | 'pool' | 'instant' | 'primary'
  executorAccountName: string
  attempts: number
  cleanupState: string
  cleanupMessage: string
  deliveredFileId: string
  createdAt: number
  updatedAt: number
}

export interface CloudDownloadReceipt {
  accepted: boolean
  queued?: boolean
  relayed?: boolean
  relayJobId?: string
  job?: ED2KRelayJob
}
