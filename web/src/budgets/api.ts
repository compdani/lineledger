import { clientFor } from '@/auth/clients'

/**
 * Staff budget API.
 *
 * GET    /api/lineledger/companies/{slug}/budgets
 * POST   /api/lineledger/companies/{slug}/budgets
 * GET    /api/lineledger/companies/{slug}/budgets/seed
 * GET    /api/lineledger/companies/{slug}/budgets/{id}
 * PUT    /api/lineledger/companies/{slug}/budgets/{id}
 * DELETE /api/lineledger/companies/{slug}/budgets/{id}
 * POST   /api/lineledger/companies/{slug}/budgets/{id}/duplicate
 *
 * Month one is the first month of the company's fiscal year. The seed
 * endpoint returns the prior year's actuals for the form's "start from"
 * options.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface BudgetLine {
  account: number
  months: number[]
}

export interface BudgetRecord {
  id: number
  record_id: string
  name: string
  fiscal_year: number
  class_id?: number
  location_id?: number
  notes?: string
  lines_count?: number
  lines: BudgetLine[]
}

export interface BudgetSavePayload {
  name: string
  fiscal_year: number
  class_id: number | null
  location_id: number | null
  notes: string
  lines: BudgetLine[]
}

export interface BudgetLease {
  token: string
  version: string
}

export interface BudgetSeedOptions {
  fiscalYear: number
  classId?: number | null
  locationId?: number | null
}

/** The company's fiscal anchor, read from the server so the grid never uses the browser's date. */
export interface BudgetOptions {
  fiscal_year_start_month: number
  today: string
  default_fiscal_year: number
}

export interface BudgetsApi {
  list(slug: string): Promise<BudgetRecord[]>
  get(slug: string, id: number): Promise<BudgetRecord>
  options(slug: string): Promise<BudgetOptions>
  create(slug: string, payload: BudgetSavePayload): Promise<BudgetRecord>
  update(slug: string, id: number, payload: BudgetSavePayload, lease?: BudgetLease): Promise<BudgetRecord>
  remove(slug: string, id: number, lease?: BudgetLease): Promise<void>
  duplicate(slug: string, id: number): Promise<BudgetRecord>
  seed(slug: string, options: BudgetSeedOptions): Promise<BudgetLine[]>
}

export interface BudgetsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class BudgetsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'BudgetsApiError'
    this.status = status
    this.payload = payload
  }
}

function budgetsBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/budgets`
}

function itemPath(slug: string, id: number): string {
  return `${budgetsBase(slug)}/${encodeURIComponent(String(id))}`
}

export function createBudgetsApi(options: BudgetsApiOptions = {}): BudgetsApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    let body = init.body
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new BudgetsApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new BudgetsApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function leaseHeaders(lease?: BudgetLease): HeadersInit | undefined {
    if (!lease) {
      return undefined
    }
    return { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version }
  }

  return {
    async list(slug) {
      const result = await request<{ items: BudgetRecord[] | null }>(budgetsBase(slug))
      return Array.isArray(result.items) ? result.items.map(normalize) : []
    },

    async get(slug, id) {
      return normalize(await request<BudgetRecord>(itemPath(slug, id)))
    },

    async options(slug) {
      return request<BudgetOptions>(`${budgetsBase(slug)}/options`)
    },

    async create(slug, payload) {
      return normalize(await request<BudgetRecord>(budgetsBase(slug), { method: 'POST', body: payload as unknown as BodyInit }))
    },

    async update(slug, id, payload, lease) {
      return normalize(
        await request<BudgetRecord>(itemPath(slug, id), {
          method: 'PUT',
          body: payload as unknown as BodyInit,
          headers: leaseHeaders(lease),
        }),
      )
    },

    async remove(slug, id, lease) {
      await request<null>(itemPath(slug, id), { method: 'DELETE', headers: leaseHeaders(lease) })
    },

    async duplicate(slug, id) {
      return normalize(await request<BudgetRecord>(`${itemPath(slug, id)}/duplicate`, { method: 'POST' }))
    },

    async seed(slug, seed) {
      const query = new URLSearchParams({ fiscal_year: String(seed.fiscalYear) })
      if (seed.classId) {
        query.set('class', String(seed.classId))
      }
      if (seed.locationId) {
        query.set('location', String(seed.locationId))
      }
      const result = await request<{ items: BudgetLine[] | null }>(`${budgetsBase(slug)}/seed?${query.toString()}`)
      return Array.isArray(result.items) ? result.items.map(normalizeLine) : []
    },
  }
}

function normalize(record: BudgetRecord): BudgetRecord {
  return {
    ...record,
    class_id: record.class_id ?? 0,
    location_id: record.location_id ?? 0,
    notes: record.notes ?? '',
    lines_count: record.lines_count ?? 0,
    lines: Array.isArray(record.lines) ? record.lines.map(normalizeLine) : [],
  }
}

function normalizeLine(line: BudgetLine): BudgetLine {
  const months = Array.isArray(line.months) ? line.months.map((value) => Number(value) || 0) : []
  while (months.length < 12) {
    months.push(0)
  }
  return { account: Number(line.account) || 0, months: months.slice(0, 12) }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text)
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  return status === 0 ? 'network' : `Request failed (${status}).`
}

export const budgetsApi: BudgetsApi = createBudgetsApi()
