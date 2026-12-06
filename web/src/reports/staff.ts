import { clientFor } from '@/auth/clients'
import { safeInternalPath } from '@/format'
import { ReportsApiError } from './api'

export interface CatalogReport {
  key: string
  label: string
  description: string
  icon?: string
  path: string
  companyScoped: boolean
  available: boolean
  printable: boolean
}

export interface AuditVerification {
  company_id: string
  ok: boolean
  checked_rows: number
  first_sequence: number
  last_sequence: number
  tip_hash: string
  issues?: Array<{ code: string; sequence: number; message: string }>
}

export interface ReportCategory {
  label: string
  reports: CatalogReport[]
}

export interface ReportDefinition {
  label: string
  parameters: string[]
  printable: boolean
  filter_options?: Record<string, ReportActionOption[]>
  recognize_deferred?: boolean
}

export type ReportCell = string | number | boolean | string[] | null

interface Drill {
  path: string
  query?: Record<string, string[]>
}

export interface ReportColumn {
  key: string
  label: string
  type: 'text' | 'date' | 'cents' | 'integer' | 'decimal' | 'boolean' | 'list'
}

export interface ReportRow {
  values: Record<string, ReportCell>
  drills?: Record<string, Drill>
}

export interface ReportTable {
  key: string
  label?: string
  columns: ReportColumn[]
  rows: ReportRow[]
  totals?: Record<string, ReportCell>
}

export interface StaffReport {
  key: string
  currency: string
  parameters: {
    neg?: string
    units?: string
    start?: string
    end?: string
    as_of?: string
    bucket?: string
    page?: number
    per_page?: number
    prior?: { start?: string; end?: string; as_of?: string }
  }
  tables: ReportTable[]
}

export interface ReportFile {
  blob: Blob
  name: string
}

export type ReportQuery = Record<string, string>

export type ReportActionOption = { id: number; label: string; code?: string }
export type DeferralOptions = { date: string; warn_date?: string; liabilities: ReportActionOption[]; revenues: ReportActionOption[] }
export type DeferredContribution = { liability_id: number; revenue_id: number; date: string; amount_cents: number; memo: string; idempotency_key: string; confirm_warnings?: boolean }

export interface StaffReportApi {
  customers(company: string, q: string, signal?: AbortSignal): Promise<ReportActionOption[]>
  assignAR(company: string, customer: number, lines: number[]): Promise<{ updated: number }>
  deferralOptions(company: string): Promise<DeferralOptions>
  recognizeDeferred(company: string, input: DeferredContribution): Promise<unknown>
  catalog(company: string, signal?: AbortSignal): Promise<{ categories: ReportCategory[] }>
  definition(company: string, key: string, signal?: AbortSignal): Promise<ReportDefinition>
  run(company: string, key: string, query: ReportQuery, signal?: AbortSignal): Promise<StaffReport>
  statement(company: string, contactID: number, query: ReportQuery, signal?: AbortSignal): Promise<StaffReport>
  export(company: string, key: string, query: ReportQuery, format: 'csv' | 'xlsx', signal?: AbortSignal): Promise<ReportFile>
  print(company: string, key: string, query: ReportQuery, signal?: AbortSignal): Promise<ReportFile>
  verifyAudit(company: string, signal?: AbortSignal): Promise<AuditVerification>
}

export function createStaffReportApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): StaffReportApi {
  const base = (company: string) => `/api/lineledger/companies/${encodeURIComponent(company)}/reports`
  const runPath = (company: string, key: string) => `${base(company)}/view/${encodeURIComponent(key)}`

  async function request(path: string, query: ReportQuery, accept: string, signal?: AbortSignal, body?: object): Promise<Response> {
    const params = new URLSearchParams(query).toString()
    const headers = new Headers({ Accept: accept })
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    let response: Response
    try {
      if (body) headers.set('Content-Type', 'application/json')
      response = await fetchImpl(params ? `${path}?${params}` : path, {
        headers, signal, ...(body ? { method: 'POST', body: JSON.stringify(body) } : {}),
      })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new ReportsApiError(0, 'Could not reach LineLedger.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      throw new ReportsApiError(response.status, payload?.message || 'Could not load this report.', payload)
    }
    return response
  }

  async function json<T>(path: string, query: ReportQuery, signal?: AbortSignal): Promise<T> {
    return (await request(path, query, 'application/json', signal)).json()
  }

  async function file(path: string, query: ReportQuery, fallback: string, signal?: AbortSignal): Promise<ReportFile> {
    const response = await request(path, query, '*/*', signal)
    const disposition = response.headers.get('Content-Disposition') ?? ''
    const name = /filename="?([a-z0-9._-]+)/i.exec(disposition)?.[1] ?? fallback
    return { blob: await response.blob(), name }
  }

  const deferredPath = (company: string) => `${base(company)}/statement-of-operations/recognize-deferred`
  return {
    customers: (company, q, signal) => json(`${base(company)}/unattributed-ar/customers`, { q }, signal),
    assignAR: async (company, customer, lines) =>
      (await request(`${base(company)}/unattributed-ar/assign`, {}, 'application/json', undefined, { customer_id: customer, line_ids: lines })).json(),
    deferralOptions: (company) => json(deferredPath(company), {}),
    recognizeDeferred: async (company, input) =>
      (await request(deferredPath(company), {}, 'application/json', undefined, input)).json(),
    catalog: (company, signal) => json(base(company), {}, signal),
    definition: (company, key, signal) => json(`${runPath(company, key)}/definition`, {}, signal),
    run: (company, key, query, signal) => json(runPath(company, key), query, signal),
    statement: (company, contactID, query, signal) =>
      json(
        `/api/lineledger/companies/${encodeURIComponent(company)}/customers/${contactID}/statement`,
        query,
        signal,
      ),
    export: (company, key, query, format, signal) =>
      file(`${runPath(company, key)}/export/${format}`, query, `${key}.${format}`, signal),
    print: (company, key, query, signal) =>
      file(`${base(company)}/print/${encodeURIComponent(key)}`, query, `${key}.pdf`, signal),
    verifyAudit: (company, signal) =>
      json<AuditVerification>(`${base(company)}/audit-log/verify`, {}, signal),
  }
}

export const staffReportApi = createStaffReportApi()

export function reportKey(path: string): string {
  if (path.startsWith('reports.') || path === 'payroll.reports.register') return path
  switch (path) {
    case '1099-summary': return 'reports.form-1099'
    case 'sales-by-rep-detail': return 'reports.sales-by-rep-detail'
    case 'contact-statement': return 'reports.contact-statement'
    case 'stock-history': return 'reports.inventory-movement'
    case 'payroll-register': return 'payroll.reports.register'
    default: return `reports.${path}`
  }
}

export function reportDrill(company: string, drill?: Drill): { path: string; query?: Drill['query'] } | undefined {
  if (!drill) return
  const prefix = `/api/lineledger/companies/${company}/`
  const path = safeInternalPath(drill.path)
  if (!path?.startsWith(prefix)) return
  const destination = path.slice(prefix.length)
  if (/^journal-entries\/\d+$/.test(destination)) {
    return { path: `/${company}/accounting/${destination}`, query: drill.query }
  }
  if (/^(reports\/[a-z0-9-]+(?:\/\d+)?|contacts\/\d+|sales-receipts\/\d+|inventory\/items\/\d+\/stock-history)$/.test(destination)) {
    return { path: `/${company}/${destination}`, query: drill.query }
  }
}

export function reportMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Could not load this report.'
}
