import { clientFor } from '@/auth/clients'
import { ReportsApiError } from './api'
import type { ReportFile, ReportQuery, StaffReport } from './staff'

/**
 * Combined report groups (cross-company). Mirrors internal/web/report_groups.go
 * and the Laravel /settings/report-groups routes.
 */

const API_PREFIX = '/api/lineledger/settings/report-groups'
const REPORT_PREFIX = '/api/lineledger/report-groups'

export interface CombinedAccountRef {
  company: string
  account: number
}

export interface CombinedLineSetting {
  name: string
  type: string
  subtype?: string
  cash_flow_activity?: string
  accounts: CombinedAccountRef[]
}

export interface ReportGroup {
  id: string
  name: string
  currency_code?: string
  companies: string[]
  settings: {
    lines?: CombinedLineSetting[]
    sections?: Record<string, CombinedSection[]>
    [key: string]: unknown
  }
  account_labels?: Record<string, Record<string, string>>
  can_edit?: boolean
  updated?: string
}

export interface ReportGroupPayload {
  name: string
  companies: string[]
  settings?: Record<string, unknown>
  updated?: string
}

export interface CombinedSection {
  name: string
  bucket: string
  lines: number[]
}

export interface CombinedReport extends StaffReport {
  currency_mismatches?: { company: string; currency: string }[]
  nonprofit?: boolean
}

export interface CombinedReportApi {
  list(signal?: AbortSignal): Promise<{ items: ReportGroup[] }>
  get(id: string, signal?: AbortSignal): Promise<ReportGroup>
  create(payload: ReportGroupPayload, signal?: AbortSignal): Promise<ReportGroup>
  update(id: string, payload: ReportGroupPayload, signal?: AbortSignal): Promise<ReportGroup>
  remove(id: string, signal?: AbortSignal): Promise<void>
  report(id: string, key: string, query: ReportQuery, signal?: AbortSignal): Promise<CombinedReport>
  export(id: string, key: string, query: ReportQuery, format: 'csv' | 'xlsx' | 'pdf', signal?: AbortSignal): Promise<ReportFile>
  sections(id: string, key: string, signal?: AbortSignal): Promise<{ items: CombinedSection[]; can_edit: boolean }>
  saveSections(id: string, key: string, sections: CombinedSection[], signal?: AbortSignal): Promise<{ items: CombinedSection[]; can_edit: boolean }>
}

export type ReportGroupsApi = CombinedReportApi

export function createReportGroupsApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): ReportGroupsApi {
  async function request(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<Response> {
    const headers = new Headers({ Accept: 'application/json' })
    if (body !== undefined) headers.set('Content-Type', 'application/json')
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    let response: Response
    try {
      response = await fetchImpl(path, {
        method,
        headers,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
        signal,
      })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new ReportsApiError(0, 'Could not reach LineLedger.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      throw new ReportsApiError(response.status, payload?.message || 'Could not save this report group.', payload)
    }
    return response
  }

  async function json<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return (await request(method, path, body, signal)).json()
  }

  function reportPath(id: string, key: string): string {
    return `${REPORT_PREFIX}/${encodeURIComponent(id)}/${encodeURIComponent(key)}`
  }

  async function file(path: string, query: ReportQuery, fallback: string, signal?: AbortSignal): Promise<ReportFile> {
    const params = new URLSearchParams(query).toString()
    const headers = new Headers({ Accept: '*/*' })
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    let response: Response
    try {
      response = await fetchImpl(params ? `${path}?${params}` : path, { headers, signal })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new ReportsApiError(0, 'Could not reach LineLedger.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      throw new ReportsApiError(response.status, payload?.message || 'Could not export this report.', payload)
    }
    const disposition = response.headers.get('Content-Disposition') ?? ''
    const name = /filename="?([a-z0-9._-]+)/i.exec(disposition)?.[1] ?? fallback
    return { blob: await response.blob(), name }
  }

  return {
    list: (signal) => json('GET', API_PREFIX, undefined, signal),
    get: (id, signal) => json('GET', `${API_PREFIX}/${encodeURIComponent(id)}/edit`, undefined, signal),
    create: (payload, signal) => json('POST', API_PREFIX, payload, signal),
    update: (id, payload, signal) => json('PUT', `${API_PREFIX}/${encodeURIComponent(id)}/edit`, payload, signal),
    remove: async (id, signal) => {
      await request('DELETE', `${API_PREFIX}/${encodeURIComponent(id)}`, undefined, signal)
    },
    report: (id, key, query, signal) => {
      const params = new URLSearchParams(query).toString()
      return json('GET', params ? `${reportPath(id, key)}?${params}` : reportPath(id, key), undefined, signal)
    },
    export: (id, key, query, format, signal) =>
      file(`${reportPath(id, key)}/export/${format}`, query, `${key}.${format}`, signal),
    sections: (id, key, signal) => json('GET', `${reportPath(id, key)}/sections`, undefined, signal),
    saveSections: (id, key, sections, signal) =>
      json('PUT', `${reportPath(id, key)}/sections`, sections, signal),
  }
}

export const reportGroupsApi = createReportGroupsApi()

export function reportGroupMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Could not load report groups.'
}
