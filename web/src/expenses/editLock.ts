import { clientFor } from '@/auth/clients'

/**
 * Staff expense edit leases. Heartbeat and release use the shared token routes.
 * Acquire is the purchasing expense record, addressed by its PocketBase id.
 */

const ACQUIRE_PREFIX = '/api/lineledger/companies'
const HEARTBEAT_PATH = '/api/lineledger/edit-locks/heartbeat'
const RELEASE_PATH = '/api/lineledger/edit-locks/release'

export interface ExpenseLockLease {
  acquired: boolean
  enabled?: boolean
  token?: string
  version?: string
  changed_at_ms?: number
  noun?: string
  message?: string
  holder_name?: string
}

export interface ExpenseLockHeartbeat {
  status: string
  version?: string
}

export interface ExpenseEditLocks {
  acquire(slug: string, recordId: string, takeOver?: boolean): Promise<ExpenseLockLease>
  heartbeat(token: string, active: boolean): Promise<ExpenseLockHeartbeat>
  release(token: string): Promise<void>
}

export interface ExpenseEditLockClientOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export function createExpenseEditLocks(options: ExpenseEditLockClientOptions = {}): ExpenseEditLocks {
  const baseURL = options.baseUrl ?? ''

  async function request(path: string, body: unknown): Promise<Response> {
    const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
    const token = options.token ? options.token() : clientFor('staff').authStore.token || null
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    return fetchImpl(`${baseURL}${path}`, { method: 'POST', headers, body: JSON.stringify(body) })
  }

  return {
    async acquire(slug, recordId, takeOver = false) {
      const response = await request(`${ACQUIRE_PREFIX}/${encodeURIComponent(slug)}/edit-locks`, {
        resource: 'expenses',
        record_id: recordId,
        take_over: takeOver,
      })
      const payload = await readJSON(response)
      if (!response.ok) {
        throw new Error(messageOf(payload, response.status))
      }
      return parseLease(payload)
    },
    async heartbeat(token, active) {
      const response = await request(HEARTBEAT_PATH, { token, active })
      const payload = await readJSON(response)
      if (!response.ok) {
        throw new Error(messageOf(payload, response.status))
      }
      const row = asRecord(payload)
      return {
        status: typeof row.status === 'string' ? row.status : 'lost',
        ...(typeof row.version === 'string' ? { version: row.version } : {}),
      }
    },
    async release(token) {
      const response = await request(RELEASE_PATH, { token })
      if (!response.ok && response.status !== 204) {
        const payload = await readJSON(response)
        throw new Error(messageOf(payload, response.status))
      }
    },
  }
}

export const expenseEditLocks = createExpenseEditLocks()

function parseLease(payload: unknown): ExpenseLockLease {
  const row = asRecord(payload)
  if (row.enabled === false) {
    return { acquired: true, enabled: false }
  }
  const holder = asRecord(row.holder)
  const holderName = typeof holder.name === 'string' ? holder.name : undefined
  return {
    acquired: row.acquired === true,
    ...(typeof row.token === 'string' ? { token: row.token } : {}),
    ...(typeof row.version === 'string' ? { version: row.version } : {}),
    ...(typeof row.changed_at_ms === 'number' ? { changed_at_ms: row.changed_at_ms } : {}),
    ...(typeof row.noun === 'string' ? { noun: row.noun } : {}),
    ...(typeof row.message === 'string' ? { message: row.message } : {}),
    ...(holderName ? { holder_name: holderName } : {}),
  }
}

async function readJSON(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function messageOf(payload: unknown, status: number): string {
  const row = asRecord(payload)
  return typeof row.message === 'string' && row.message.trim() ? row.message : `Edit lock request failed (${status}).`
}

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? (value as Record<string, unknown>) : {}
}
