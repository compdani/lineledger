import { describe, expect, it } from 'vitest'
import {
  QuickBooksApiError,
  createQuickBooksApi,
  type QuickBooksApi,
  type QuickBooksRun,
} from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function installFetch(
  respond: (call: CapturedCall) => Response,
): { calls: CapturedCall[]; fetchImpl: typeof fetch } {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      headers: new Headers(init?.headers),
      body: init?.body,
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

function client(respond: (call: CapturedCall) => Response): {
  api: QuickBooksApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createQuickBooksApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const RUN: QuickBooksRun = {
  id: 'run-1',
  mode: 'opening_balance',
  status: 'in_progress',
  conversion_date: '2025-12-31',
  current_step: 1,
  step_key: 'setup',
  steps: ['setup', 'chart_of_accounts'],
  revision: 1,
  fencing_token: 0,
  open_invoices_use_original_date: true,
  open_bills_use_original_date: true,
  auto_create_accounts: false,
  link_contact_names: true,
  reconstruct_documents: false,
  source_format: 'csv',
  step_results: {},
  is_fresh: true,
}

const BASE = '/api/lineledger/companies/acme/import-from-quickbooks'

describe('QuickBooks API client', () => {
  it('starts or resumes a run with the staff bearer token and no JSON content type on GET', async () => {
    const { api, calls } = client(() => jsonResponse(RUN))

    await expect(api.startOrResumeRun('acme')).resolves.toEqual(RUN)

    expect(calls).toHaveLength(1)
    expect(calls[0].url).toBe(`${BASE}/run`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('binds backup chart review, preview and approval to one run and job', async () => {
    const { api, calls } = client(() => jsonResponse({}))
    const selection = { fencing_token: 4, source_sha256: 'hash', selected_ids: [0xff110014] }
    const approval = { ...selection, destination: 'Acme', approval: 'plan' }
    const path = `${BASE}/run/run%201/backup/job%201/chart`

    await api.reviewBackupChart('acme', 'run 1', 'job 1')
    await api.previewBackupChart('acme', 'run 1', 'job 1', selection)
    await api.commitBackupChart('acme', 'run 1', 'job 1', approval)

    expect(calls.map(({ url, method }) => [url, method])).toEqual([
      [path, 'GET'], [`${path}/preview`, 'POST'], [`${path}/commit`, 'POST'],
    ])
    expect(JSON.parse(String(calls[1].body))).toEqual(selection)
    expect(JSON.parse(String(calls[2].body))).toEqual(approval)
    expect(calls.every(({ headers }) => headers.get('authorization') === 'Bearer staff-token')).toBe(true)
  })

  it('binds backup payment selections and approvals to the staged job', async () => {
    const { api, calls } = client(() => jsonResponse({}))
    const selection = {
      fencing_token: 4, source_sha256: 'hash', term_ids: [3], methods: { 3: 'cheque' as const },
    }
    const approval = { ...selection, destination: 'Acme', approval: 'plan' }
    const path = `${BASE}/run/run%201/backup/job%201/configuration`

    await api.previewBackupConfiguration('acme', 'run 1', 'job 1', selection)
    await api.commitBackupConfiguration('acme', 'run 1', 'job 1', approval)

    expect(calls.map(({ url, method }) => [url, method])).toEqual([
      [`${path}/preview`, 'POST'], [`${path}/commit`, 'POST'],
    ])
    expect(JSON.parse(String(calls[0].body))).toEqual(selection)
    expect(JSON.parse(String(calls[1].body))).toEqual(approval)
  })

  it('passes mode and conversion_date as run query parameters', async () => {
    const { api, calls } = client(() => jsonResponse({ ...RUN, mode: 'full_history' }))

    await api.startOrResumeRun('acme', { mode: 'full_history', conversionDate: '2024-01-31' })

    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/run`)
    expect(url.searchParams.get('mode')).toBe('full_history')
    expect(url.searchParams.get('conversion_date')).toBe('2024-01-31')
  })

  it('updates setup with a JSON PATCH body', async () => {
    const { api, calls } = client(() => jsonResponse(RUN))

    await api.updateSetup('acme', {
      mode: 'full_history',
      history_start_date: '2024-01-01',
      source_format: 'iif',
      auto_create_accounts: true,
      link_contact_names: false,
      reconstruct_documents: true,
    })

    expect(calls[0].url).toBe(`${BASE}/run/setup`)
    expect(calls[0].method).toBe('PATCH')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      mode: 'full_history',
      history_start_date: '2024-01-01',
      source_format: 'iif',
      auto_create_accounts: true,
      link_contact_names: false,
      reconstruct_documents: true,
    })
  })

  it('sends step, skip, finalize, abandon, and rollback commands', async () => {
    const { api, calls } = client((call) => {
      if (call.url.endsWith('/run/abandon')) {
        return jsonResponse({ run: RUN, removed_journal_entries: 2 })
      }
      if (call.url.endsWith('/run/rollback')) {
        return jsonResponse({ removed_journal_entries: 5 })
      }
      return jsonResponse(RUN)
    })

    await api.jumpToStep('acme', 7)
    await api.skipStep('acme', 'items')
    await api.finalizeRun('acme', true)
    await expect(api.abandonRun('acme')).resolves.toEqual({ run: RUN, removed_journal_entries: 2 })
    await expect(api.rollbackFullHistory('acme')).resolves.toEqual({ removed_journal_entries: 5 })

    expect(calls.map((call) => [call.url, call.method])).toEqual([
      [`${BASE}/run/step`, 'POST'],
      [`${BASE}/run/skip`, 'POST'],
      [`${BASE}/run/finalize`, 'POST'],
      [`${BASE}/run/abandon`, 'POST'],
      [`${BASE}/run/rollback`, 'POST'],
    ])
    expect(JSON.parse(String(calls[0].body))).toEqual({ step: 7 })
    expect(JSON.parse(String(calls[1].body))).toEqual({ step: 'items' })
    expect(JSON.parse(String(calls[2].body))).toEqual({ lock_books: true })
  })

  it('uses the run-scoped inspection route for backup uploads and actions', async () => {
    const inspection = { id: 'backup-1', status: 'queued' }
    const { api, calls } = client((call) =>
      call.method === 'GET' ? jsonResponse({ inspection }) : jsonResponse(inspection),
    )
    const file = new File(['synthetic'], 'backup.qbb')

    await expect(api.inspectBackup('acme', 'run-1', 7, file)).resolves.toEqual(inspection)
    await expect(api.getBackupInspection('acme', 'run-1')).resolves.toEqual(inspection)
    await api.retryBackupInspection('acme', 'run-1', 'backup-1')
    await api.dismissBackupInspection('acme', 'run-1', 'backup-1')

    const path = `${BASE}/run/run-1/backup`
    expect(calls.map(({ url, method }) => [url, method])).toEqual([
      [path, 'POST'],
      [path, 'GET'],
      [`${path}/backup-1/retry`, 'POST'],
      [`${path}/backup-1`, 'DELETE'],
    ])
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
    const form = calls[0].body as FormData
    expect(form.get('file')).toEqual(file)
    expect(form.get('fencing_token')).toBe('7')
  })

  it('builds a template URL for the requested step', () => {
    const { api } = client(() => jsonResponse({}))
    expect(api.templateUrl('acme', 'chart_of_accounts')).toBe(`${BASE}/templates/chart_of_accounts`)
  })

  it('downloads a CSV template with staff bearer auth and server filename', async () => {
    const { api, calls } = client(
      () =>
        new Response('code,name,subtype\n1000,Cash,bank\n', {
          status: 200,
          headers: {
            'content-type': 'text/csv; charset=utf-8',
            'content-disposition': 'attachment; filename="qb-import-chart_of_accounts-template.csv"',
          },
        }),
    )

    const downloaded = await api.downloadTemplate('acme', 'chart_of_accounts')

    expect(calls[0].url).toBe(`${BASE}/templates/chart_of_accounts`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(downloaded.filename).toBe('qb-import-chart_of_accounts-template.csv')
    expect(await downloaded.blob.text()).toContain('code,name,subtype')
  })

  it('falls back to the step filename and surfaces API errors when downloading a template', async () => {
    const { api } = client(
      () => new Response('name\nAcme\n', { status: 200, headers: { 'content-type': 'text/csv' } }),
    )
    const downloaded = await api.downloadTemplate('acme', 'customers')
    expect(downloaded.filename).toBe('qb-import-customers-template.csv')

    const { api: unauthorized } = client(() => jsonResponse({ message: 'Unauthorized.' }, 401))
    await expect(unauthorized.downloadTemplate('acme', 'chart_of_accounts')).rejects.toMatchObject({
      name: 'QuickBooksApiError',
      status: 401,
      message: 'Unauthorized.',
    })
  })

  it('uploads a chart file as multipart form data', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ is_dry_run: true, preview_rows: [], errors: [], created_ids: [], summary: {} }),
    )
    const file = new File(['code,name\n'], 'chart.csv', { type: 'text/csv' })

    await api.uploadChart('acme', 'preview', file)

    expect(calls[0].url).toBe(`${BASE}/chart/preview`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].body).toBeInstanceOf(FormData)
    const form = calls[0].body as FormData
    expect((form.get('file') as File).name).toBe('chart.csv')
    // Multipart requests must not set the JSON content type manually.
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('loads and saves control accounts', async () => {
    const state = { roles: [], mapping: {}, candidates: [] }
    const { api, calls } = client(() => jsonResponse(state))

    await api.getControlAccounts('acme')
    await api.saveControlAccounts('acme', { accounts_receivable: 42, inventory: 77 })

    expect(calls[0].url).toBe(`${BASE}/control-accounts`)
    expect(calls[0].method).toBe('GET')
    expect(calls[1].url).toBe(`${BASE}/control-accounts`)
    expect(calls[1].method).toBe('PUT')
    expect(JSON.parse(String(calls[1].body))).toEqual({
      mapping: { accounts_receivable: 42, inventory: 77 },
    })
  })

  it('uploads every general ledger file with the replay options', async () => {
    const { api, calls } = client(() => jsonResponse({ is_dry_run: true, preview_rows: [], errors: [] }))
    const first = new File(['a'], 'jan.csv', { type: 'text/csv' })
    const second = new File(['b'], 'feb.csv', { type: 'text/csv' })
    const types = new File(['code,name'], 'accounts.csv', { type: 'text/csv' })

    await api.uploadGeneralLedger('acme', 'commit', {
      files: [first, second],
      accountTypesFile: types,
      sourceFormat: 'iif',
      autoCreateAccounts: true,
      linkContactNames: false,
      reconstructDocuments: true,
    })

    expect(calls[0].url).toBe(`${BASE}/general-ledger/commit`)
    const form = calls[0].body as FormData
    expect(form.getAll('files').map((entry) => (entry as File).name)).toEqual(['jan.csv', 'feb.csv'])
    expect((form.get('account_types_file') as File).name).toBe('accounts.csv')
    expect(form.get('source_format')).toBe('iif')
    expect(form.get('auto_create_accounts')).toBe('1')
    expect(form.get('link_contact_names')).toBe('0')
    expect(form.get('reconstruct_documents')).toBe('1')
  })

  it('defaults general ledger contact linking on', async () => {
    const { api, calls } = client(() => jsonResponse({ is_dry_run: true, preview_rows: [], errors: [] }))

    await api.uploadGeneralLedger('acme', 'preview', {
      files: [new File(['a'], 'jan.csv', { type: 'text/csv' })],
    })

    const form = calls[0].body as FormData
    expect(form.get('source_format')).toBe('csv')
    expect(form.get('link_contact_names')).toBe('1')
    expect(form.get('auto_create_accounts')).toBe('0')
    expect(form.get('reconstruct_documents')).toBe('0')
  })

  it('starts, polls and cancels the durable replay job', async () => {
    const job = { id: 'job-1', status: 'queued', progress_done: 0, progress_total: 10 }
    const { api, calls } = client((call) => {
      if (call.url.endsWith('/cancel')) {
        return jsonResponse({ ...job, status: 'canceled' })
      }
      if (call.url.endsWith('/jobs/job-1')) {
        return jsonResponse({ ...job, status: 'running', progress_done: 4, progress_total: 10 })
      }
      return jsonResponse(job, 202)
    })

    await api.startGeneralLedgerReplay('acme', {
      files: [new File(['a'], 'jan.csv', { type: 'text/csv' })],
    })
    expect(calls[0].url).toBe(`${BASE}/general-ledger/commit`)
    expect(calls[0].method).toBe('POST')

    await expect(api.getReplayJob('acme', 'job-1')).resolves.toMatchObject({ status: 'running', progress_done: 4 })
    expect(calls[1].url).toBe(`${BASE}/general-ledger/jobs/job-1`)
    expect(calls[1].method).toBe('GET')

    await expect(api.cancelReplayJob('acme', 'job-1')).resolves.toMatchObject({ status: 'canceled' })
    expect(calls[2].url).toBe(`${BASE}/general-ledger/jobs/job-1/cancel`)
    expect(calls[2].method).toBe('POST')
  })

  it('uploads a trial balance with its conversion date', async () => {
    const { api, calls } = client(() => jsonResponse({ is_dry_run: true, preview_rows: [], errors: [] }))

    await api.uploadTrialBalance('acme', 'preview', '2025-12-31', new File(['x'], 'tb.csv'))

    expect(calls[0].url).toBe(`${BASE}/trial-balance/preview`)
    const form = calls[0].body as FormData
    expect(form.get('conversion_date')).toBe('2025-12-31')
    expect((form.get('file') as File).name).toBe('tb.csv')
  })

  it('posts subledger form data to the step route', async () => {
    const { api, calls } = client(() => jsonResponse({ is_dry_run: false, preview_rows: [], errors: [] }))
    const form = new FormData()
    form.append('file', new File(['x'], 'customers.csv'))

    await api.uploadSubledgerStep('acme', 'customers', 'commit', form)

    expect(calls[0].url).toBe(`${BASE}/customers/commit`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].body).toBe(form)
  })

  it('surfaces server error messages and network failures', async () => {
    const conflict = client(() =>
      jsonResponse({ status: 409, message: 'cannot switch migration mode after steps have been committed' }, 409),
    )

    const error = await conflict.api.updateSetup('acme', { mode: 'full_history' }).catch((err: unknown) => err)
    expect(error).toBeInstanceOf(QuickBooksApiError)
    expect((error as QuickBooksApiError).status).toBe(409)
    expect((error as QuickBooksApiError).message).toBe(
      'cannot switch migration mode after steps have been committed',
    )

    const offline = createQuickBooksApi({
      token: () => 'staff-token',
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
    })
    const networkError = await offline.startOrResumeRun('acme').catch((err: unknown) => err)
    expect(networkError).toBeInstanceOf(QuickBooksApiError)
    expect((networkError as QuickBooksApiError).status).toBe(0)
  })
})
