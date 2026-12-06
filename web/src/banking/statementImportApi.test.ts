import { describe, expect, it, vi } from 'vitest'
import {
  BankStatementImportApiError,
  createBankStatementImportApi,
  sourceFormatFromFilename,
  statementImportRequiresWarning,
  type BankStatementImportResult,
  type BankStatementMatchResult,
} from './statementImportApi'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const staged = {
  id: 9,
  account_id: 101,
  source_format: 'csv',
  original_filename: 'bank.csv',
  status: 'needs_mapping',
  size_bytes: 12,
  statement_begin_balance_cents: null,
  statement_end_balance_cents: null,
  mapping: null,
  parse_meta: { headers: ['Booked'], diagnostics: [{ code: 'mapping_required', message: 'Map columns' }] },
  line_count: 0,
  matched_count: 0,
  created_count: 0,
  duplicate_count: 0,
  lines: null,
} as unknown as BankStatementImportResult

describe('sourceFormatFromFilename', () => {
  it('accepts csv, ofx, qfx, and qbo only', () => {
    expect(sourceFormatFromFilename('Stmt.CSV')).toBe('csv')
    expect(sourceFormatFromFilename('bank.ofx')).toBe('ofx')
    expect(sourceFormatFromFilename('bank.qfx')).toBe('qfx')
    expect(sourceFormatFromFilename('bank.qbo')).toBe('qbo')
    expect(sourceFormatFromFilename('bank.pdf')).toBe('pdf')
    expect(sourceFormatFromFilename('bank.XLSX')).toBe('xlsx')
    expect(sourceFormatFromFilename('bank.xls')).toBe('xlsx')
  })
})

describe('createBankStatementImportApi', () => {
  it('lists imports with the staff bearer token and an optional account filter', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () => jsonResponse([{ id: 9 }]))
    const api = createBankStatementImportApi({
      fetchImpl,
      token: () => 'staff-token',
    })

    await api.list('acme co')
    expect(fetchImpl).toHaveBeenCalledWith(
      '/api/lineledger/companies/acme%20co/bank-statement-imports',
      expect.any(Object),
    )
    const headers = fetchImpl.mock.calls[0]?.[1]?.headers as Headers
    expect(headers.get('Authorization')).toBe('Bearer staff-token')
    expect(headers.get('Accept')).toBe('application/json')

    await api.list('acme co', 101)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme%20co/bank-statement-imports?account_id=101',
      expect.any(Object),
    )

    fetchImpl.mockResolvedValueOnce(jsonResponse(null))
    await expect(api.list('acme co')).resolves.toEqual([])
  })

  it('uploads one file and one JSON options part without forcing Content-Type', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () => jsonResponse(staged, 201))
    const api = createBankStatementImportApi({
      fetchImpl,
      token: () => 'tok',
    })
    const file = new File(['Booked,Total\n'], 'bank.csv', { type: 'text/csv' })

    const result = await api.preview(
      'juniper-co',
      file,
      { account_id: 101, source_format: 'csv' },
      'bank-stage-1',
    )

    expect(result.lines).toEqual([])
    expect(result.parse_meta.diagnostics).toHaveLength(1)
    const init = fetchImpl.mock.calls[0]?.[1]
    expect(init?.method).toBe('POST')
    const headers = init?.headers as Headers
    expect(headers.get('Idempotency-Key')).toBe('bank-stage-1')
    expect(headers.get('Content-Type')).toBeNull()
    const body = init?.body as FormData
    expect(body).toBeInstanceOf(FormData)
    expect(body.get('options')).toBe(JSON.stringify({ account_id: 101, source_format: 'csv' }))
    expect(body.get('file')).toBeInstanceOf(File)
    expect((body.get('file') as File).name).toBe('bank.csv')
  })

  it('resupplies the file when applying an explicit mapping', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () => jsonResponse({ ...staged, status: 'parsed', lines: [] }))
    const api = createBankStatementImportApi({
      fetchImpl,
      token: () => 'tok',
    })
    const file = new File(['Booked,Total\n'], 'bank.csv', { type: 'text/csv' })
    const mapping = {
      amountMode: 'single' as const,
      dateColumn: 'Booked',
      descriptionColumns: ['Label'],
      amountColumn: 'Total',
      debitColumn: '',
      creditColumn: '',
      balanceColumn: '',
      checkNumberColumn: '',
      dateFormat: 'Y-m-d',
      decimalSeparator: '.' as const,
      flipSign: false,
    }

    await api.applyMapping('juniper-co', 9, file, { mapping }, 'map-1')

    expect(fetchImpl).toHaveBeenCalledWith(
      '/api/lineledger/companies/juniper-co/bank-statement-imports/9/mapping',
      expect.objectContaining({ method: 'PUT' }),
    )
    const body = fetchImpl.mock.calls[0]?.[1]?.body as FormData
    expect(JSON.parse(String(body.get('options')))).toEqual({ mapping })
    expect((body.get('file') as File).name).toBe('bank.csv')
  })

  it('previews matches with GET and persists them with POST JSON', async () => {
    const preview: BankStatementMatchResult = {
      import_id: 9,
      account_id: 101,
      account_currency: 'CAD',
      status: 'parsed',
      date_tolerance_days: 4,
      persisted: false,
      summary: { total: 1, matched: 1, suggested: 0, unmatched: 0, duplicate: 0 },
      lines: [],
    }
    const fetchImpl = vi.fn<typeof fetch>(async () => jsonResponse(preview))
    const api = createBankStatementImportApi({
      fetchImpl,
      token: () => 'tok',
    })

    await api.get('juniper-co', 9)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/juniper-co/bank-statement-imports/9',
      expect.any(Object),
    )

    const dryRun = await api.previewMatches('juniper-co', 9)
    expect(dryRun.persisted).toBe(false)
    const previewInit = fetchImpl.mock.calls[1]?.[1]
    expect(previewInit?.method).toBeUndefined()
    expect(String(fetchImpl.mock.calls[1]?.[0])).toBe(
      '/api/lineledger/companies/juniper-co/bank-statement-imports/9/matches',
    )

    await api.persistMatches('juniper-co', 9, { date_tolerance_days: 0 })
    const persistInit = fetchImpl.mock.calls[2]?.[1]
    expect(persistInit?.method).toBe('POST')
    expect(persistInit?.body).toBe(JSON.stringify({ date_tolerance_days: 0 }))
    expect((persistInit?.headers as Headers).get('Content-Type')).toBe('application/json')
  })

  it('surfaces API and network failures', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () =>
      jsonResponse({ message: 'Check the statement file, account, and mapping options.' }, 422),
    )
    const api = createBankStatementImportApi({
      fetchImpl,
      token: () => null,
    })

    await expect(api.get('acme', 4)).rejects.toMatchObject({
      name: 'BankStatementImportApiError',
      status: 422,
      message: 'Check the statement file, account, and mapping options.',
    })

    fetchImpl.mockRejectedValueOnce(new Error('offline'))
    await expect(api.list('acme')).rejects.toMatchObject({
      name: 'BankStatementImportApiError',
      status: 0,
      message: 'network',
    })
  })

  it('confirms a proposed match, commits with an explicit choice, and records a line', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input)
      if (url.endsWith('/unconfirmed-suggestions')) {
        return jsonResponse({ unconfirmed_suggestion_count: 2 })
      }
      if (url.endsWith('/matches/confirm')) {
        return jsonResponse({
          import: { ...staged, status: 'ready', lines: [] },
          confirmed_count: 1,
          confirmed_line_ids: [4],
        })
      }
      if (url.endsWith('/commit')) {
        return jsonResponse({
          import: { ...staged, status: 'committed', lines: [] },
          reconciliation: { id: 77, account_id: 101, statement_date: '2026-05-31', status: 'in_progress' },
          reconciliation_reused: false,
          confirmed_line_ids: [4],
          marked_journal_line_ids: [50],
          matched_count: 1,
          created_count: 0,
          duplicate_count: 0,
          ignored_count: 0,
          preserved_unmatched_count: 0,
          preserved_suggested_count: 0,
          preserved_for_review_count: 0,
          unconfirmed_suggestion_count: 0,
        })
      }
      if (url.endsWith('/record')) {
        return jsonResponse({
          line: { id: 4, match_status: 'created' },
          bank_statement_import_id: 9,
          journal_entry_id: 80,
          journal_entry_no: 'JE-000080',
          replayed: false,
        })
      }
      return jsonResponse({ message: `unexpected ${url} ${init?.method ?? 'GET'}` }, 500)
    })
    const api = createBankStatementImportApi({ fetchImpl, token: () => 'tok' })

    await expect(api.countUnconfirmedSuggestions('juniper-co', 9)).resolves.toBe(2)

    await api.confirmMatches('juniper-co', 9, [{ statement_line_id: 4, journal_line_id: 50 }], 'confirm-1')
    const confirmInit = fetchImpl.mock.calls[1]?.[1]
    expect(confirmInit?.method).toBe('POST')
    expect(String(fetchImpl.mock.calls[1]?.[0])).toBe(
      '/api/lineledger/companies/juniper-co/bank-statement-imports/9/matches/confirm',
    )
    expect(confirmInit?.body).toBe(JSON.stringify({ selections: [{ statement_line_id: 4, journal_line_id: 50 }] }))
    expect((confirmInit?.headers as Headers).get('Idempotency-Key')).toBe('confirm-1')
    expect((confirmInit?.headers as Headers).get('Content-Type')).toBe('application/json')

    const committed = await api.commit(
      'juniper-co',
      9,
      { leave_unconfirmed: true, confirm_warnings: true },
      'commit-1',
    )
    expect(committed.reconciliation.id).toBe(77)
    expect(committed.import.lines).toEqual([])
    const commitInit = fetchImpl.mock.calls[2]?.[1]
    expect(commitInit?.body).toBe(JSON.stringify({ leave_unconfirmed: true, confirm_warnings: true }))
    expect((commitInit?.headers as Headers).get('Idempotency-Key')).toBe('commit-1')

    await api.recordLine('juniper-co', 4, { account_id: 102 }, 'record-1')
    const recordInit = fetchImpl.mock.calls[3]?.[1]
    expect(String(fetchImpl.mock.calls[3]?.[0])).toBe(
      '/api/lineledger/companies/juniper-co/bank-statement-lines/4/record',
    )
    expect(recordInit?.body).toBe(JSON.stringify({ account_id: 102 }))
    expect((recordInit?.headers as Headers).get('Idempotency-Key')).toBe('record-1')
  })

  it('lists eligible open bills for one committed statement line', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () =>
      jsonResponse([
        { id: 7, bill_no: 'BILL-7', bill_type: 'vendor', due_date: '2026-05-20', open_balance_cents: 2500 },
        { id: 0, bill_no: 'SKIP', bill_type: 'vendor', due_date: '2026-05-21', open_balance_cents: 100 },
        null,
      ]),
    )
    const api = createBankStatementImportApi({ fetchImpl, token: () => 'tok' })

    await expect(api.listOpenBills('juniper co', 4, 12)).resolves.toEqual([
      {
        id: 7,
        bill_no: 'BILL-7',
        bill_type: 'vendor',
        due_date: '2026-05-20',
        open_balance_cents: 2500,
      },
    ])
    expect(String(fetchImpl.mock.calls[0]?.[0])).toBe(
      '/api/lineledger/companies/juniper%20co/bank-statement-lines/4/open-bills?contact_id=12',
    )
    expect((fetchImpl.mock.calls[0]?.[1]?.headers as Headers).get('Authorization')).toBe('Bearer tok')

    fetchImpl.mockResolvedValueOnce(jsonResponse(null))
    await expect(api.listOpenBills('juniper-co', 4, 12)).resolves.toEqual([])
  })

  it('treats only the period-warning payload as a confirmation prompt', () => {
    const warning = new BankStatementImportApiError(
      409,
      'Confirm the backdated statement warning before continuing.',
      { data: { confirmation_required: true } },
    )
    const suggestions = new BankStatementImportApiError(
      409,
      'Confirm the remaining suggestions or leave them for review before committing.',
      { data: { unconfirmed_suggestion_count: 2 } },
    )
    const branch = new BankStatementImportApiError(422, 'This transaction requires an expense or bill payment.', {
      data: { branch: 'expense' },
    })

    expect(statementImportRequiresWarning(warning)).toBe(true)
    expect(statementImportRequiresWarning(suggestions)).toBe(false)
    expect(statementImportRequiresWarning(branch)).toBe(false)
    expect(suggestions.message).toBe('Confirm the remaining suggestions or leave them for review before committing.')
    expect(branch.message).toBe('This transaction requires an expense or bill payment.')
  })
})
