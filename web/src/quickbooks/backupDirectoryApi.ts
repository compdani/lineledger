import { clientFor } from '@/auth/clients'

export const backupDirectoryRoles = ['customer', 'job', 'vendor', 'payee', 'class'] as const
export type BackupDirectoryRole = typeof backupDirectoryRoles[number]

export interface BackupDirectoryKey {
  role: BackupDirectoryRole
  id: number
}

export interface BackupDirectoryRow extends BackupDirectoryKey {
  name: string
  parent?: BackupDirectoryKey
  action: string
  reason?: string
}

export interface BackupDirectoryReview {
  source_sha256: string
  fencing_token: number
  decoder: string
  scope: string
  native_active_status: string
  diagnostic?: string
  decoded_totals: Partial<Record<BackupDirectoryRole, number>>
  shown_totals: Partial<Record<BackupDirectoryRole, number>>
  truncated: boolean
  selection_limit: number
  rows: BackupDirectoryRow[]
}

export interface BackupDirectorySelection {
  source_sha256: string
  fencing_token: number
  selected: BackupDirectoryKey[]
  create_as_active: boolean
}

export interface BackupDirectoryApproval extends BackupDirectorySelection {
  approval: string
  destination: string
}

export interface BackupDirectoryReceipt {
  destination: string
  created: number
  matched: number
}

export interface BackupDirectoryPlan extends BackupDirectoryReceipt {
  approval?: string
  rows?: BackupDirectoryRow[]
  requires_active_approval?: boolean
}

export interface BackupDirectorySource {
  slug: string
  runId: string
  jobId: string
}

export interface BackupDirectoryApi {
  review(source: BackupDirectorySource): Promise<BackupDirectoryReview>
  preview(source: BackupDirectorySource, selection: BackupDirectorySelection): Promise<BackupDirectoryPlan>
  commit(source: BackupDirectorySource, approval: BackupDirectoryApproval): Promise<BackupDirectoryReceipt>
}

function directoryPath({ slug, runId, jobId }: BackupDirectorySource): string {
  return `/api/lineledger/companies/${encodeURIComponent(slug)}/import-from-quickbooks/run/${encodeURIComponent(runId)}/backup/${encodeURIComponent(jobId)}/directory`
}

export const backupDirectoryApi: BackupDirectoryApi = {
  review(source) {
    return clientFor('staff').send<BackupDirectoryReview>(directoryPath(source), {
      method: 'GET',
      headers: { Accept: 'application/json' },
    })
  },
  preview(source, body) {
    return clientFor('staff').send<BackupDirectoryPlan>(`${directoryPath(source)}/preview`, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body,
    })
  },
  commit(source, body) {
    return clientFor('staff').send<BackupDirectoryReceipt>(`${directoryPath(source)}/commit`, {
      method: 'POST',
      headers: { Accept: 'application/json' },
      body,
    })
  },
}
