import { clientFor } from '@/auth/clients'
import { ReportsApiError } from './api'
import type { ReportFile } from './staff'

/**
 * Management report packages. Mirrors internal/web/saved_reports.go for the
 * report_packages collection and Laravel's Management Reports page: packages
 * belong to one staff user in one company, and each download re-resolves the
 * period and re-checks access to every report.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface PackageItem {
  report_key: string
  label?: string
}

export interface ReportPackageSettings {
  title?: string
  subtitle?: string
  period_preset: string
  comparison_basis: string
  show_cover?: boolean
  show_logo?: boolean
  show_toc?: boolean
  preliminary_text?: string
  end_notes?: string
  items: PackageItem[]
}

export interface ReportPackage {
  id: string
  name: string
  settings: ReportPackageSettings
  updated?: string
}

export interface ReportPackagePayload {
  name: string
  settings: ReportPackageSettings
  updated?: string
}

export interface ManagementApi {
  list(company: string, signal?: AbortSignal): Promise<{ items: ReportPackage[] }>
  create(company: string, payload: ReportPackagePayload, signal?: AbortSignal): Promise<ReportPackage>
  update(company: string, id: string, payload: ReportPackagePayload, signal?: AbortSignal): Promise<ReportPackage>
  remove(company: string, id: string, signal?: AbortSignal): Promise<void>
  download(company: string, id: string, signal?: AbortSignal): Promise<ReportFile>
}

export function createManagementApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): ManagementApi {
  const base = (company: string) => `${API_PREFIX}/${encodeURIComponent(company)}/reports/management`

  async function request(path: string, method: string, body?: unknown, signal?: AbortSignal): Promise<Response> {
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
      throw new ReportsApiError(response.status, payload?.message || 'Could not save this package.', payload)
    }
    return response
  }

  async function json<T>(path: string, method: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return (await request(path, method, body, signal)).json()
  }

  return {
    list: (company, signal) => json(base(company), 'GET', undefined, signal),
    create: (company, payload, signal) => json(base(company), 'POST', payload, signal),
    update: (company, id, payload, signal) =>
      json(`${base(company)}/${encodeURIComponent(id)}`, 'PUT', payload, signal),
    remove: async (company, id, signal) => {
      await request(`${base(company)}/${encodeURIComponent(id)}`, 'DELETE', undefined, signal)
    },
    download: async (company, id, signal) => {
      const response = await request(`${base(company)}/${encodeURIComponent(id)}/export/pdf`, 'GET', undefined, signal)
      const disposition = response.headers.get('Content-Disposition') ?? ''
      const name = /filename="?([a-z0-9._-]+)/i.exec(disposition)?.[1] ?? 'management-report.pdf'
      return { blob: await response.blob(), name }
    },
  }
}

export const managementApi = createManagementApi()

export function managementMessage(error: unknown): string {
  return error instanceof Error ? error.message : 'Could not load management packages.'
}
