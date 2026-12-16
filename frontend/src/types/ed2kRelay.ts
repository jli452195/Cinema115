export type RelayStatus = 'queued' | 'running' | 'completed' | 'attention' | 'failed' | 'cancelled'

export interface ED2KRelayJob {
  id: string
  sourceModule: string
  name: string
  size: number
  primaryTargetPath: string
  status: RelayStatus
  message: string
  cleanupState: string
  cleanupMessage: string
}

export interface CloudDownloadReceipt {
  accepted: boolean
  relayed?: boolean
  relayJobId?: string
  job?: ED2KRelayJob
}
