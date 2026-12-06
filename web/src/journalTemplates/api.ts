import { clientFor } from '@/auth/clients'

/**
 * Staff journal-entry templates.
 *
 * GET    /api/lineledger/companies/{slug}/journal-entry-templates
 * POST   /api/lineledger/companies/{slug}/journal-entry-templates
 * PUT    /api/lineledger/companies/{slug}/journal-entry-templates/{id}
 * DELETE /api/lineledger/companies/{slug}/journal-entry-templates/{id}
 * POST   /api/lineledger/companies/{slug}/journal-entry-templates/{id}/journal-drafts
 *
 * A template stores a reusable home-currency journal layout. Creating a draft
 * uses the existing journal draft service and never posts.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export interface JournalTemplateLine {
  account_id: number
  debit_cents: number
  credit_cents: number
  memo: string
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface JournalTemplateSummary {
  id: number
  record_id: string
  name: string
  is_active: boolean
  line_count: number
  updated: string
}

export interface JournalTemplateDetail extends JournalTemplateSummary {
  lines: JournalTemplateLine[]
}

export interface JournalTemplateLinePayload {
  account_id: number
  debit: string
  credit: string
  memo: string
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface JournalTemplatePayload {
  name: string
  is_active: boolean
  lines: JournalTemplateLinePayload[]
}

export interface JournalDraftResult {
  entry_id: number
  entry_no: string
  revision: number
  posted: boolean
  reversal_id: number
  replayed: boolean
}

export interface JournalTemplatesApi {
  list(slug: string, page?: number): Promise<{ items: JournalTemplateSummary[]; meta?: { page: number; per_page: number; total: number; total_pages: number } }>
  get(slug: string, id: number): Promise<JournalTemplateDetail>
  create(slug: string, payload: JournalTemplatePayload): Promise<JournalTemplateDetail>
  update(
    slug: string,
    id: number,
    payload: JournalTemplatePayload,
    lease?: { token?: string; version?: string },
  ): Promise<JournalTemplateDetail>
  remove(slug: string, id: number, lease?: { token?: string; version?: string }): Promise<void>
  createDraft(
    slug: string,
    id: number,
    payload: { date: string; memo: string },
    idempotencyKey?: string,
  ): Promise<JournalDraftResult>
}

export interface JournalTemplatesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class JournalTemplatesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'JournalTemplatesApiError'
    this.status = status
    this.payload = payload
  }
}

export function createJournalTemplatesApi(
  options: JournalTemplatesApiOptions = {},
): JournalTemplatesApi {
  const baseURL = options.baseUrl ?? ''

  async function request<T>(
    path: string,
    method = 'GET',
    body?: unknown,
    lease?: { token?: string; version?: string },
  ): Promise<T> {
    const headers = new Headers({ Accept: 'application/json' })
    const token = options.token ? options.token() : clientFor('staff').authStore.token || null
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json')
    }
    if (lease?.token) {
      headers.set('X-Edit-Lock-Token', lease.token)
    }
    if (lease?.version) {
      headers.set('X-Edit-Lock-Version', lease.version)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    const response = await fetchImpl(`${baseURL}${path}`, {
      method,
      headers,
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    })
    const text = await response.text()
    let payload: unknown = null
    if (text) {
      try {
        payload = JSON.parse(text) as unknown
      } catch {
        payload = text
      }
    }
    if (!response.ok) {
      const row = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {}
      throw new JournalTemplatesApiError(
        response.status,
        typeof row.message === 'string' ? row.message : `Journal template request failed (${response.status}).`,
        payload,
      )
    }
    return payload as T
  }

  const collection = (slug: string) => `${companyBase(slug)}/journal-entry-templates`

  return {
    list(slug, page) {
      return request(page && page > 1 ? `${collection(slug)}?page=${page}` : collection(slug))
    },
    get(slug, id) {
      return request(`${collection(slug)}/${id}`)
    },
    create(slug, payload) {
      return request(collection(slug), 'POST', payload)
    },
    update(slug, id, payload, lease) {
      return request(`${collection(slug)}/${id}`, 'PUT', payload, lease)
    },
    async remove(slug, id, lease) {
      await request(`${collection(slug)}/${id}`, 'DELETE', undefined, lease)
    },
    createDraft(slug, id, payload, idempotencyKey) {
      const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
      const token = options.token ? options.token() : clientFor('staff').authStore.token || null
      if (token) {
        headers.set('Authorization', `Bearer ${token}`)
      }
      if (idempotencyKey) {
        headers.set('Idempotency-Key', idempotencyKey)
      }
      const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
      return fetchImpl(`${baseURL}${collection(slug)}/${id}/journal-drafts`, {
        method: 'POST',
        headers,
        body: JSON.stringify(payload),
      }).then(async (response) => {
        const text = await response.text()
        let parsed: unknown = null
        if (text) {
          try {
            parsed = JSON.parse(text) as unknown
          } catch {
            parsed = text
          }
        }
        if (!response.ok) {
          const row = parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {}
          throw new JournalTemplatesApiError(
            response.status,
            typeof row.message === 'string' ? row.message : `Journal draft request failed (${response.status}).`,
            parsed,
          )
        }
        return parsed as JournalDraftResult
      })
    },
  }
}

export const journalTemplatesApi = createJournalTemplatesApi()
