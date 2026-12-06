import { clientFor } from '@/auth/clients'
import { ReportsApiError } from './api'
import type { ReportFile } from './staff'

/**
 * Saved (memorized) reports, saved report groups, favourites and report email
 * schedules. Mirrors internal/web/saved_reports.go and
 * internal/web/report_email.go: every route is company-scoped and owned by the
 * signed-in staff user.
 */

const API_PREFIX = '/api/lineledger/companies'

export type SavedReportKind = 'memorized' | 'memorized-groups' | 'favorites'

export interface SavedReportRow {
  id: string
  name: string
  report_key: string
  group?: string
  /** Saved query parameters as url.Values-style arrays. */
  settings?: Record<string, string[]>
  updated?: string
}

export interface SavedReportPayload {
  name?: string
  report_key: string
  group?: string
  settings?: Record<string, string[]>
  updated?: string
}

export type ScheduleFrequency = 'weekly' | 'monthly' | 'quarterly' | 'semi_annual' | 'annual'
export type ScheduleAnchor = 'day_of_month' | 'last_day' | 'last_business_day'
export type ScheduleEndType = 'never' | 'on_date' | 'after_occurrences'

export interface ReportEmailSchedule {
  id: string
  report?: string
  group?: string
  recipients: string[]
  subject?: string
  body?: string
  attach_xlsx?: boolean
  frequency?: ScheduleFrequency
  start_date?: string
  day_of_month?: number
  day_anchor?: ScheduleAnchor
  end_type?: ScheduleEndType
  end_date?: string
  max_occurrences?: number
  occurrences_generated?: number
  next_run_date?: string
  is_active?: boolean
  paused_reason?: string
}

export interface SchedulePayload {
  report?: string
  group?: string
  recipients: string[]
  subject?: string
  body?: string
  attach_xlsx?: boolean
  frequency: ScheduleFrequency
  start_date: string
  day_of_month?: number
  day_anchor?: ScheduleAnchor
  end_type: ScheduleEndType
  end_date?: string
  max_occurrences?: number
}

export interface ReportEmailHistoryRow {
  id: string
  report: string
  scheduled_on: string
  state: string
  attempts: number
  finished_at: string
  sent: boolean
  error: string
}

export interface SavedReportsApi {
  list(company: string, kind: SavedReportKind, signal?: AbortSignal): Promise<{ items: SavedReportRow[] }>
  create(company: string, kind: SavedReportKind, payload: SavedReportPayload, signal?: AbortSignal): Promise<SavedReportRow>
  update(company: string, kind: SavedReportKind, id: string, payload: SavedReportPayload, signal?: AbortSignal): Promise<SavedReportRow>
  remove(company: string, kind: SavedReportKind, id: string, signal?: AbortSignal): Promise<void>
  listSchedules(company: string, signal?: AbortSignal): Promise<{ items: ReportEmailSchedule[] }>
  createSchedule(company: string, payload: SchedulePayload, signal?: AbortSignal): Promise<ReportEmailSchedule>
  updateSchedule(company: string, id: string, payload: SchedulePayload, signal?: AbortSignal): Promise<ReportEmailSchedule>
  removeSchedule(company: string, id: string, signal?: AbortSignal): Promise<void>
  history(company: string, id: string, signal?: AbortSignal): Promise<{ items: ReportEmailHistoryRow[]; limit: number }>
  downloadGroup(company: string, id: string, signal?: AbortSignal): Promise<ReportFile>
}

export function createSavedReportsApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): SavedReportsApi {
  const base = (company: string) => `${API_PREFIX}/${encodeURIComponent(company)}/reports`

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
      throw new ReportsApiError(response.status, payload?.message || 'Could not save this report.', payload)
    }
    return response
  }

  async function json<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return (await request(method, path, body, signal)).json()
  }

  return {
    list: (company, kind, signal) => json('GET', `${base(company)}/${kind}`, undefined, signal),
    create: (company, kind, payload, signal) => json('POST', `${base(company)}/${kind}`, payload, signal),
    update: (company, kind, id, payload, signal) =>
      json('PUT', `${base(company)}/${kind}/${encodeURIComponent(id)}`, payload, signal),
    remove: async (company, kind, id, signal) => {
      await request('DELETE', `${base(company)}/${kind}/${encodeURIComponent(id)}`, undefined, signal)
    },
    listSchedules: (company, signal) => json('GET', `${base(company)}/email-schedules`, undefined, signal),
    createSchedule: (company, payload, signal) => json('POST', `${base(company)}/email-schedules`, payload, signal),
    updateSchedule: (company, id, payload, signal) =>
      json('PUT', `${base(company)}/email-schedules/${encodeURIComponent(id)}`, payload, signal),
    removeSchedule: async (company, id, signal) => {
      await request('DELETE', `${base(company)}/email-schedules/${encodeURIComponent(id)}`, undefined, signal)
    },
    history: (company, id, signal) =>
      json('GET', `${base(company)}/email-schedules/${encodeURIComponent(id)}/history`, undefined, signal),
    downloadGroup: async (company, id, signal) => {
      const response = await request(
        'GET',
        `${base(company)}/memorized-groups/${encodeURIComponent(id)}/export/zip`,
        undefined,
        signal,
      )
      const disposition = response.headers.get('Content-Disposition') ?? ''
      const name = /filename="?([a-z0-9._-]+)/i.exec(disposition)?.[1] ?? 'memorized-reports.zip'
      return { blob: await response.blob(), name }
    },
  }
}

export const savedReportsApi = createSavedReportsApi()

export function savedReportMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Could not load saved reports.'
}
