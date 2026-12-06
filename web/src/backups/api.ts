import { clientFor } from '@/auth/clients'

export interface BackupOperation {
  id: string
  state: 'preview' | 'pending' | 'running' | 'ready' | 'completed' | 'failed' | 'cancelled' | 'expired'
  created: string
  expires_at?: string
  error?: string
  capability?: string
  link_expires?: number
  preview?: { name: string; referenced_users: number; matched_users: number; schema_version: number }
  company?: { id: string; slug: string; name: string }
}

export class BackupError extends Error {
  constructor(message: string, readonly code = '') {
    super(message)
  }
}

const restorePath = '/api/lineledger/company-restores'

function exportPath(slug: string): string {
  return `/api/lineledger/companies/${encodeURIComponent(slug)}/backups`
}

async function request(path: string, init: RequestInit = {}): Promise<Response> {
  const headers = new Headers(init.headers)
  const token = clientFor('staff').authStore.token
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const response = await fetch(path, { ...init, headers, cache: 'no-store' })
  if (!response.ok) {
    const problem = await response.json().catch(() => ({})) as {message?: string; code?: string}
    throw new BackupError(problem.message || 'The backup request failed.', problem.code)
  }
  return response
}

export const backups = {
  async list(slug: string): Promise<BackupOperation[]> {
    return (await request(exportPath(slug))).json()
  },
  async create(slug: string): Promise<BackupOperation> {
    return (await request(exportPath(slug), { method: 'POST' })).json()
  },
  async remove(slug: string, id: string): Promise<void> {
    await request(`${exportPath(slug)}/${encodeURIComponent(id)}`, { method: 'DELETE' })
  },
  async download(slug: string, operation: BackupOperation): Promise<void> {
    const query = new URLSearchParams({ expires: String(operation.link_expires ?? ''), signature: operation.capability ?? '' })
    const response = await request(`/${encodeURIComponent(slug)}/settings/backup-and-export/${encodeURIComponent(operation.id)}/download?${query}`)
    const url = URL.createObjectURL(await response.blob())
    const link = document.createElement('a')
    link.href = url
    link.download = `lineledger-backup-${slug}-${operation.id}.zip`
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1_000)
  },
  async restores(): Promise<BackupOperation[]> {
    return (await request(restorePath)).json()
  },
  async stage(file: File): Promise<BackupOperation> {
    return (await request(restorePath, { method: 'POST', headers: { 'Content-Type': 'application/zip' }, body: file })).json()
  },
  async confirm(id: string): Promise<BackupOperation> {
    return (await request(`${restorePath}/${encodeURIComponent(id)}/confirm`, { method: 'POST' })).json()
  },
  async cancel(id: string): Promise<void> {
    await request(`${restorePath}/${encodeURIComponent(id)}`, { method: 'DELETE' })
  },
}
