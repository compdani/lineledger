import { clientFor } from '@/auth/clients'

/**
 * Staff bank-statement staging API.
 *
 * Mirrors internal/web/bank_statement_imports.go. Uploads are multipart with
 * one `file` part and one JSON `options` part. Matching preview is read-only.
 * Persisted matches can be confirmed, then a ready import can be committed
 * onto a reconciliation. Recording a committed line posts a direct journal, a
 * home-currency bill payment, or a home-currency expense. Purchase-tax fields
 * belong only on that expense.
 */

const API_PREFIX = '/api/lineledger/companies'

function importsBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/bank-statement-imports`
}

export type BankStatementSourceFormat = 'csv' | 'xlsx' | 'ofx' | 'qfx' | 'qbo' | 'pdf'

export type BankStatementImportStatus =
  | 'uploaded'
  | 'parsing'
  | 'needs_mapping'
  | 'parsed'
  | 'matching'
  | 'ready'
  | 'committed'
  | 'failed'
  | (string & {})

export type StatementLineMatchStatus =
  | 'unmatched'
  | 'suggested'
  | 'matched'
  | 'created'
  | 'ignored'
  | 'duplicate'
  | (string & {})

export interface ColumnMapping {
  amountMode: 'single' | 'debit_credit'
  dateColumn: string
  descriptionColumns: string[]
  amountColumn: string
  debitColumn: string
  creditColumn: string
  balanceColumn: string
  checkNumberColumn: string
  dateFormat: string
  decimalSeparator: '.' | ','
  flipSign: boolean
}

export interface StatementDiagnostic {
  row?: number
  code: string
  field?: string
  message: string
}

export interface BankStatementParseMeta {
  parser?: string
  format?: string
  mapping_source?: string
  encoding?: string
  delimiter?: string
  date_format?: string
  date_format_ambiguous?: boolean
  decimal_separator?: string
  amount_mode?: string
  flip_sign?: boolean
  header_signature?: string
  headers?: string[]
  sample_rows?: Array<Record<string, string>>
  sampled_rows?: number
  has_more_rows?: boolean
  total_rows_read?: number
  rows_skipped?: number
  currency?: string
  diagnostics?: StatementDiagnostic[]
  diagnostics_total?: number
  diagnostics_truncated?: boolean
}

export interface BankStatementLine {
  id: number
  bank_statement_import_id: number
  account_id: number
  line_order: number
  txn_date: string
  amount_cents: number
  description: string
  check_number?: string
  reference?: string
  external_id?: string
  fingerprint: string
  balance_cents: number | null
  match_status: StatementLineMatchStatus
  match_confidence: number | null
  match_reason?: string
  matched_journal_line_id: number | null
  created_journal_entry_id: number | null
  suggested_account_id?: number | null
  suggested_contact_id?: number | null
  suggested_bill_id?: number | null
  suggested_bill_allocations?: BankStatementBillAllocation[]
  suggested_tax_code_id?: number | null
  suggested_secondary_tax_code_id?: number | null
  suggestion_source?: string
}

export interface BankStatementImportResult {
  id: number
  account_id: number
  source_format: string
  original_filename?: string
  source_sha256?: string
  size_bytes: number
  status: BankStatementImportStatus
  mapping_source?: string
  statement_begin_date?: string
  statement_end_date?: string
  statement_begin_balance_cents: number | null
  statement_end_balance_cents: number | null
  mapping: ColumnMapping | null
  parse_meta: BankStatementParseMeta
  line_count: number
  matched_count: number
  created_count: number
  duplicate_count: number
  error_message?: string
  lines: BankStatementLine[]
  replayed?: boolean
}

export interface BankStatementImportSummary {
  id: number
  account_id: number
  source_format: string
  original_filename?: string
  status: BankStatementImportStatus
  statement_begin_date?: string
  statement_end_date?: string
  statement_begin_balance_cents: number | null
  statement_end_balance_cents: number | null
  line_count: number
  matched_count: number
  created_count: number
  duplicate_count: number
  error_message?: string
  created?: string
}

export interface BankStatementPreviewOptions {
  account_id: number
  source_format?: BankStatementSourceFormat
  idempotency_key?: string
}

export interface BankStatementMappingOptions {
  mapping: ColumnMapping
  save_profile?: boolean
  profile_name?: string
  profile_company_wide?: boolean
  idempotency_key?: string
}

export interface BankStatementMatchRequest {
  date_tolerance_days?: number
  include_suggestions?: boolean
}

export interface BankStatementMatchSummary {
  total: number
  matched: number
  suggested: number
  unmatched: number
  duplicate: number
}

export interface BankStatementMatchedCandidate {
  journal_line_id: number
  journal_entry_id: number
  entry_no: string
  entry_date: string
  amount_cents: number
  currency_code: string
  entry_memo?: string
  line_memo?: string
}

export interface BankStatementMatchLine {
  line: BankStatementLine
  candidate?: BankStatementMatchedCandidate
}

export interface BankStatementMatchResult {
  import_id: number
  account_id: number
  account_currency: string
  statement_currency?: string
  currency_mismatch?: boolean
  status: BankStatementImportStatus
  date_tolerance_days: number
  persisted: boolean
  summary: BankStatementMatchSummary
  lines: BankStatementMatchLine[]
}

/** One proposed existing journal line the operator is confirming. */
export interface BankStatementMatchSelection {
  statement_line_id: number
  journal_line_id?: number
}

export interface BankStatementConfirmMatchesResult {
  import: BankStatementImportResult
  confirmed_count: number
  confirmed_line_ids: number[]
  replayed?: boolean
}

export interface BankStatementCommitRequest {
  confirm_matches?: BankStatementMatchSelection[]
  leave_unconfirmed?: boolean
  confirm_warnings?: boolean
}

/** Reconciliation fields the import screen needs in order to open the workspace. */
export interface BankStatementReconciliationLink {
  id: number
  account_id: number
  statement_date?: string
  status: string
}

export interface BankStatementCommitResult {
  import: BankStatementImportResult
  reconciliation: BankStatementReconciliationLink
  reconciliation_reused: boolean
  confirmed_line_ids: number[]
  marked_journal_line_ids: number[]
  matched_count: number
  created_count: number
  duplicate_count: number
  ignored_count: number
  preserved_unmatched_count: number
  preserved_suggested_count: number
  preserved_for_review_count: number
  unconfirmed_suggestion_count: number
  replayed?: boolean
}

export interface BankStatementBillAllocation {
  bill_id: number
  amount_cents: number
}

/** Open home-currency bill the statement review screen may pay from an outflow. */
export interface BankStatementOpenBill {
  id: number
  bill_no: string
  bill_type: string
  due_date: string
  open_balance_cents: number
}

/** Record a direct journal, pay open bills, or post an expense. */
export interface BankStatementRecordRequest {
  account_id?: number
  contact_id?: number
  bill_id?: number
  bill_allocations?: BankStatementBillAllocation[]
  tax_code_id?: number
  secondary_tax_code_id?: number
  remember_vendor_default?: boolean
  confirm_warnings?: boolean
}

export interface BankStatementLineRecordResult {
  line: BankStatementLine
  bank_statement_import_id: number
  journal_entry_id: number
  journal_entry_no: string
  bill_payment_id?: number
  bill_payment_no?: string
  expense_id?: number
  bank_journal_line_id: number
  contra_journal_line_id: number
  entry_date: string
  account_currency: string
  home_currency: string
  amount_cents: number
  home_amount_cents: number
  fx_rate?: string
  replayed?: boolean
}

export interface BankStatementImportApi {
  list(slug: string, accountId?: number | null): Promise<BankStatementImportSummary[]>
  get(slug: string, id: number): Promise<BankStatementImportResult>
  preview(
    slug: string,
    file: File,
    options: BankStatementPreviewOptions,
    idempotencyKey?: string,
  ): Promise<BankStatementImportResult>
  applyMapping(
    slug: string,
    id: number,
    file: File,
    options: BankStatementMappingOptions,
    idempotencyKey?: string,
  ): Promise<BankStatementImportResult>
  previewMatches(slug: string, id: number): Promise<BankStatementMatchResult>
  persistMatches(
    slug: string,
    id: number,
    body?: BankStatementMatchRequest,
  ): Promise<BankStatementMatchResult>
  countUnconfirmedSuggestions(slug: string, id: number): Promise<number>
  confirmMatches(
    slug: string,
    id: number,
    selections: BankStatementMatchSelection[],
    idempotencyKey?: string,
  ): Promise<BankStatementConfirmMatchesResult>
  commit(
    slug: string,
    id: number,
    body: BankStatementCommitRequest,
    idempotencyKey?: string,
  ): Promise<BankStatementCommitResult>
  recordLine(
    slug: string,
    lineId: number,
    body: BankStatementRecordRequest,
    idempotencyKey?: string,
  ): Promise<BankStatementLineRecordResult>
  listOpenBills(slug: string, lineId: number, contactId: number): Promise<BankStatementOpenBill[]>
}

export interface BankStatementImportApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class BankStatementImportApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'BankStatementImportApiError'
    this.status = status
    this.payload = payload
  }
}

export function sourceFormatFromFilename(name: string): BankStatementSourceFormat | null {
  const ext = name.split('.').pop()?.toLowerCase()
  if (ext === 'xls') {
    // Both spreadsheet extensions use the Excel mapping workflow.
    return 'xlsx'
  }
  if (ext === 'csv' || ext === 'xlsx' || ext === 'ofx' || ext === 'qfx' || ext === 'qbo' || ext === 'pdf') {
    return ext
  }
  return null
}

export function createBankStatementImportApi(
  options: BankStatementImportApiOptions = {},
): BankStatementImportApi {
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
      throw new BankStatementImportApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new BankStatementImportApiError(
        response.status,
        errorMessage(payload, response.status),
        payload,
      )
    }
    return payload as T
  }

  function upload<T>(
    path: string,
    method: string,
    file: File,
    options: unknown,
    idempotencyKey?: string,
  ): Promise<T> {
    const form = new FormData()
    form.append('file', file, file.name)
    form.append('options', JSON.stringify(options))
    const headers = new Headers()
    if (idempotencyKey) {
      headers.set('Idempotency-Key', idempotencyKey)
    }
    return request<T>(path, { method, body: form, headers })
  }

  function itemPath(slug: string, id: number): string {
    return `${importsBase(slug)}/${encodeURIComponent(String(id))}`
  }

  return {
    async list(slug, accountId) {
      const base = importsBase(slug)
      const path =
        accountId !== undefined && accountId !== null && accountId > 0
          ? `${base}?${new URLSearchParams({ account_id: String(accountId) }).toString()}`
          : base
      const rows = await request<BankStatementImportSummary[] | null>(path)
      return rows ?? []
    },

    async get(slug, id) {
      return normalizeImport(await request<BankStatementImportResult>(itemPath(slug, id)))
    },

    async preview(slug, file, options, idempotencyKey) {
      return normalizeImport(
        await upload<BankStatementImportResult>(importsBase(slug), 'POST', file, options, idempotencyKey),
      )
    },

    async applyMapping(slug, id, file, options, idempotencyKey) {
      return normalizeImport(
        await upload<BankStatementImportResult>(
          `${itemPath(slug, id)}/mapping`,
          'PUT',
          file,
          options,
          idempotencyKey,
        ),
      )
    },

    async previewMatches(slug, id) {
      return normalizeMatch(
        await request<BankStatementMatchResult>(`${itemPath(slug, id)}/matches`),
      )
    },

    async persistMatches(slug, id, body = {}) {
      return normalizeMatch(
        await request<BankStatementMatchResult>(`${itemPath(slug, id)}/matches`, {
          method: 'POST',
          body: body as BodyInit,
        }),
      )
    },

    async countUnconfirmedSuggestions(slug, id) {
      const payload = await request<{ unconfirmed_suggestion_count?: number } | null>(
        `${itemPath(slug, id)}/unconfirmed-suggestions`,
      )
      const count = payload?.unconfirmed_suggestion_count
      return typeof count === 'number' && Number.isFinite(count) && count > 0 ? count : 0
    },

    async confirmMatches(slug, id, selections, idempotencyKey) {
      return normalizeConfirm(
        await request<BankStatementConfirmMatchesResult>(`${itemPath(slug, id)}/matches/confirm`, {
          method: 'POST',
          body: { selections } as unknown as BodyInit,
          headers: idempotencyHeaders(idempotencyKey),
        }),
      )
    },

    async commit(slug, id, body, idempotencyKey) {
      return normalizeCommit(
        await request<BankStatementCommitResult>(`${itemPath(slug, id)}/commit`, {
          method: 'POST',
          body: body as unknown as BodyInit,
          headers: idempotencyHeaders(idempotencyKey),
        }),
      )
    },

    async recordLine(slug, lineId, body, idempotencyKey) {
      return request<BankStatementLineRecordResult>(recordPath(slug, lineId), {
        method: 'POST',
        body: body as unknown as BodyInit,
        headers: idempotencyHeaders(idempotencyKey),
      })
    },

    async listOpenBills(slug, lineId, contactId) {
      const path = `${openBillsPath(slug, lineId)}?${new URLSearchParams({
        contact_id: String(contactId),
      }).toString()}`
      return normalizeOpenBills(await request<unknown>(path))
    },
  }
}

function recordPath(slug: string, lineId: number): string {
  return `${statementLinePath(slug, lineId)}/record`
}

function openBillsPath(slug: string, lineId: number): string {
  return `${statementLinePath(slug, lineId)}/open-bills`
}

function statementLinePath(slug: string, lineId: number): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/bank-statement-lines/${encodeURIComponent(String(lineId))}`
}

function normalizeOpenBills(payload: unknown): BankStatementOpenBill[] {
  if (!Array.isArray(payload)) {
    return []
  }
  const bills: BankStatementOpenBill[] = []
  for (const row of payload) {
    if (!row || typeof row !== 'object') {
      continue
    }
    const item = row as Record<string, unknown>
    const id = publicId(item.id)
    const openBalance = item.open_balance_cents
    if (id === null || typeof openBalance !== 'number' || !Number.isSafeInteger(openBalance) || openBalance <= 0) {
      continue
    }
    bills.push({
      id,
      bill_no: typeof item.bill_no === 'string' ? item.bill_no : '',
      bill_type: typeof item.bill_type === 'string' ? item.bill_type : '',
      due_date: typeof item.due_date === 'string' ? item.due_date : '',
      open_balance_cents: openBalance,
    })
  }
  return bills
}

function publicId(value: unknown): number | null {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value <= 0) {
    return null
  }
  return value
}

function idempotencyHeaders(idempotencyKey?: string): Headers {
  const headers = new Headers()
  if (idempotencyKey) {
    headers.set('Idempotency-Key', idempotencyKey)
  }
  return headers
}

function normalizeImport(result: BankStatementImportResult): BankStatementImportResult {
  const meta = result.parse_meta ?? {}
  return {
    ...result,
    lines: result.lines ?? [],
    parse_meta: {
      ...meta,
      headers: meta.headers ?? [],
      sample_rows: meta.sample_rows ?? [],
      diagnostics: meta.diagnostics ?? [],
    },
  }
}

function normalizeMatch(result: BankStatementMatchResult): BankStatementMatchResult {
  return {
    ...result,
    lines: result.lines ?? [],
    summary: result.summary ?? { total: 0, matched: 0, suggested: 0, unmatched: 0, duplicate: 0 },
  }
}

function normalizeConfirm(result: BankStatementConfirmMatchesResult): BankStatementConfirmMatchesResult {
  return {
    ...result,
    import: normalizeImport(result.import),
    confirmed_line_ids: result.confirmed_line_ids ?? [],
  }
}

function normalizeCommit(result: BankStatementCommitResult): BankStatementCommitResult {
  return {
    ...result,
    import: normalizeImport(result.import),
    confirmed_line_ids: result.confirmed_line_ids ?? [],
    marked_journal_line_ids: result.marked_journal_line_ids ?? [],
  }
}

export function statementImportErrorData(payload: unknown): Record<string, unknown> | null {
  if (!payload || typeof payload !== 'object' || !('data' in payload)) {
    return null
  }
  const data = (payload as { data?: unknown }).data
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    return null
  }
  return data as Record<string, unknown>
}

/** Period-warning conflict from commit or record. Other 409s stay ordinary errors. */
export function statementImportRequiresWarning(err: unknown): boolean {
  if (!(err instanceof BankStatementImportApiError) || err.status !== 409) {
    return false
  }
  return statementImportErrorData(err.payload)?.confirmation_required === true
}

async function readPayload(response: Response): Promise<unknown> {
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

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Bank statement import request failed (${status}).`
}

export const bankStatementImportApi: BankStatementImportApi = createBankStatementImportApi()
