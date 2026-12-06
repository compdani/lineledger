import { clientFor } from '@/auth/clients'
import type { FormAccountOption } from '@/reference/api'
import { ReportsApiError } from './api'

/**
 * Company statement section mappings. Mirrors internal/web/report_sections.go:
 * sections group accounts within one anchor group and carry their own subtotal,
 * and internal/web/report_section_activity.go re-routes a balance-sheet account
 * between cash-flow activities.
 */

const API_PREFIX = '/api/lineledger/companies'

export type StatementKind = 'income-statement' | 'balance-sheet' | 'cash-flow'
export type CashFlowActivity = '' | 'operating' | 'investing' | 'financing'

export interface StatementSection {
  name: string
  group_key: string
  accounts: number[]
}

export interface ReportSectionsApi {
  accounts?(company: string, statement: StatementKind, signal?: AbortSignal): Promise<{ items: Omit<FormAccountOption, 'active'>[] }>
  get(company: string, statement: StatementKind, signal?: AbortSignal): Promise<{ items: StatementSection[] }>
  save(
    company: string,
    statement: StatementKind,
    sections: StatementSection[],
    signal?: AbortSignal,
  ): Promise<{ items: StatementSection[] }>
  moveActivity(
    company: string,
    account: number,
    activity: Exclude<CashFlowActivity, ''>,
    signal?: AbortSignal,
  ): Promise<{ account: number; activity: string }>
}

export function createReportSectionsApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): ReportSectionsApi {
  async function request<T>(path: string, method: string, body?: unknown, signal?: AbortSignal): Promise<T> {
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
      throw new ReportsApiError(response.status, payload?.message || 'Could not save these sections.', payload)
    }
    return response.json() as Promise<T>
  }

  const base = (company: string, statement: StatementKind) =>
    `${API_PREFIX}/${encodeURIComponent(company)}/reports/${statement}`

  return {
    accounts: (company, statement, signal) => request(`${base(company, statement)}/sections?picker=accounts`, 'GET', undefined, signal),
    get: (company, statement, signal) => request(`${base(company, statement)}/sections`, 'GET', undefined, signal),
    save: (company, statement, sections, signal) =>
      request(`${base(company, statement)}/sections`, 'PUT', sections, signal),
    moveActivity: (company, account, activity, signal) =>
      request(`${API_PREFIX}/${encodeURIComponent(company)}/reports/cash-flow/activity`, 'PUT', { account, activity }, signal),
  }
}

export const reportSectionsApi = createReportSectionsApi()

export function sectionsMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Could not load report sections.'
}
