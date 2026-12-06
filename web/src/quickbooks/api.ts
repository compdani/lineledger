import { clientFor } from '@/auth/clients'

/**
 * QuickBooks onboarding wizard API.
 *
 * Every request uses the active staff PocketBase bearer token. The endpoints
 * mirror internal/web/quickbooks_*.go: the wizard run lifecycle, control
 * account confirmation, and the staged file preview/commit routes.
 */

export type QuickBooksMode = 'opening_balance' | 'full_history'
export type QuickBooksStatus = 'in_progress' | 'completed' | 'abandoned'
export type QuickBooksSourceFormat = 'csv' | 'iif'
export type QuickBooksUploadMode = 'preview' | 'commit'

export interface Diagnostic {
  row: number
  message: string
}

export interface QuickBooksStepResult {
  committed_at?: string
  skipped?: boolean
  skipped_at?: string
  file_sha256?: string
  status?: 'queued' | 'running' | 'done' | 'failed' | 'canceled'
  progress?: number
  job_id?: string
  message?: string
  errors?: Diagnostic[]
  warnings?: Diagnostic[]
  [key: string]: unknown
}

export type QuickBooksJobStatus = 'queued' | 'running' | 'completed' | 'failed' | 'canceled'

/** Durable replay row polled by the wizard; result is the finished replay. */
export interface QuickBooksJob {
  id: string
  run_id: string
  kind: string
  status: QuickBooksJobStatus
  fencing_token: number
  progress_total: number
  progress_done: number
  attempts: number
  max_attempts: number
  last_error?: string
  result?: QuickBooksReplayResult
  started_at?: string
  completed_at?: string
  canceled_at?: string
  created: string
  updated: string
}

export interface QuickBooksBackupDirectory {
  contacts?: Array<{ id: number; role: 'customer' | 'job' | 'vendor' | 'payee'; name: string }>
  classes?: Array<{ id: number; name: string }>
  totals: Record<string, number>
}

export interface QuickBooksBackupJournal {
  splits: {
    candidate_records: number
    opaque_records: number
    invalid_records: number
    decoded_splits: number
    decoded_groups: number
    posting_groups: number
    nonposting_groups: number
    unresolved_groups: number
    limited?: boolean
    groups?: Array<{
      id: number
      date: string
      classification: 'posting_candidate' | 'nonposting' | 'unresolved'
      journal_number?: string
      document_type?: string
      settlement?: 'open' | 'settled'
      split_count: number
      splits: Array<{
        id: number
        account_id?: number
        account_name?: string
        account_native_type?: string
        cents?: number
        reference?: string
        memo?: string
        due_date?: string
      }>
    }>
  }
  applications: {
    candidate_records: number
    opaque_records: number
    invalid_records: number
    reciprocal_pairs: number
    unclassified_pairs: number
    supplemental_pairs?: number
    receivable_payments: number
    payable_payments: number
    vendor_credits: number
    limited?: boolean
    samples?: Array<{
      id: number
      reciprocal_id: number
      kind: 'receivable_payment' | 'payable_payment' | 'vendor_credit'
      document_group_id: number
      document_split_id: number
      related_group_id: number
      related_split_id: number
      cents: number
      date: string
    }>
  }
  documents?: {
    decoded_headers: number
    matched: number
    rejected: number
    unknown_kinds: number
    limited?: boolean
  }
  samples_omitted?: boolean
}

export interface QuickBooksBackupInventory {
  inventory_items: number
  decoded_items: number
  mapped_items: number
  movement_count: number
  movement_groups: number
  supplemental_cost_entries: number
  direct_asset_cents: string
  supplemental_asset_cents: string
  supplemental_cogs_cents: string
  asset_change_cents: string
  closing_quantity: number
  closing_asset_cents: string
  fractional_closing_quantities: number
  fractional_movement_quantities: number
  unsupported_closing_quantities: number
  unsupported_movement_quantities: number
  unattributed_asset_splits: number
  unclassified_companions: number
  unknown_item_companions: number
  conflicting_items: number
  conflicting_companions: number
  journal_incomplete: boolean
  limited?: boolean
  balances_verified: boolean
  samples_omitted?: boolean
  items?: Array<{
    id: number
    name: string
    income_account_id: number
    asset_account_id: number
    cogs_account_id: number
    closing_quantity: number
    closing_asset_cents: string
    balance_status: string
  }>
  movements?: Array<{
    group_id: number
    split_id: number
    item_id: number
    journal_account_id: number
    asset_account_id: number
    cogs_account_id: number
    quantity: number
    direct_asset_cents: string
    supplemental_asset_cents: string
    supplemental_cogs_cents: string
  }>
}

export interface QuickBooksBackupTrialBalance {
  account_count: number
  debit_cents: string
  credit_cents: string
  included_groups: number
  included_splits: number
  excluded_nonposting_groups: number
  zero_only_groups: number
  ambiguous_groups: number
  unresolved_accounts: number
  unresolved_amounts: number
  unresolved_supplemental: number
  supplemental_pairs: number
  supplemental_asset_cents: string
  supplemental_cogs_cents: string
  candidate_records: number
  opaque_records: number
  invalid_records: number
  decoded_groups: number
  earliest_date?: string
  latest_date?: string
  limited?: boolean
  inventory_limited?: boolean
  totals_withheld?: boolean
  supplemental_unverified?: boolean
  incomplete: boolean
  balanced: boolean
  projection_complete: boolean
  samples_omitted?: boolean
  rows?: Array<{
    account_id: number
    number?: string
    name?: string
    full_name?: string
    native_type?: string
    debit_cents: string
    credit_cents: string
  }>
}

export interface QuickBooksBackupOpenBalances {
  provisional: boolean
  receivables?: QuickBooksBackupOpenSide
  payables?: QuickBooksBackupOpenSide
  limited?: boolean
  samples_omitted?: boolean
  rejected_chains: number
  unresolved_chains: number
  nonposting_chains: number
  opaque_split_records: number
  rejected_link_records: number
  opaque_link_records: number
  unclassified_pairs: number
}

export interface QuickBooksBackupOpenSide {
  document_count: number
  open_cents: string
  credit_count: number
  unapplied_cents: string
  ambiguous_account_groups: number
  ambiguous_party_groups: number
  inconsistent_balance_groups: number
  groups_with_unresolved_links: number
  documents?: QuickBooksBackupOpenRow[]
  unapplied?: QuickBooksBackupOpenRow[]
}

export interface QuickBooksBackupOpenRow {
  group_id: number
  control_split_id: number
  account_id: number
  account_number?: string
  account_name?: string
  party_id: number
  party_name?: string
  date: string
  due_date?: string
  reference?: string
  original_cents: string
  balance_cents: string
  has_unresolved_links?: boolean
}

export interface QuickBooksBackupInspection extends Omit<QuickBooksJob, 'result'> {
  result?: {
    format: 'legacy_binary_qbb' | 'compound_file' | 'unknown'
    diagnostic: 'legacy_header_validated' | 'unsupported_backup' | 'unsupported_qbw' |
      'unrecognized_backup' | 'malformed_backup' | 'backup_limit'
    source_sha256: string
    decoder: string
    compressed_bytes: number
    expanded_bytes?: number
    chart_diagnostic?: 'chart_unavailable' | 'chart_limit' | 'unsupported_chart' | 'invalid_chart' | 'no_accounts' | 'restore_limit'
    chart_restorable?: boolean
    chart_created?: number
    coverage?: Array<{ class: string; status: 'decoded' | 'preview' | 'unresolved' | 'unsupported' | 'unavailable' | 'limited'; candidate_records?: number }>
    lists?: QuickBooksBackupLists
    unattributed_families?: Array<{ group: number; records: number }>
    directory?: QuickBooksBackupDirectory
    journal?: QuickBooksBackupJournal
    open_balances?: QuickBooksBackupOpenBalances
    inventory?: QuickBooksBackupInventory
    trial_balance?: QuickBooksBackupTrialBalance
    configuration_restored?: number
    // Transactions staged for the General ledger step, kept for 24 hours.
    history?: { transactions: number; lines: number; unreadable: number; receivables_cents?: number; payables_cents?: number }
    history_diagnostic?: 'history_limit'
    chart?: {
      total_rows: number
      preview_rows: Array<{
        number?: string
        full_name: string
        native_type?: string
        type_code: number
      }>
    }
  }
}

export interface QuickBooksBackupLists {
  terms?: Array<{ id: number; name: string; due_days: number; discount_percent?: number; discount_days?: number }>
  payment_methods?: Array<{ id: number; name: string }>
}

export type QuickBooksBackupPaymentClassification = 'cheque' | 'card' | 'other'

export interface QuickBooksBackupConfigurationSelection {
  fencing_token: number
  source_sha256: string
  term_ids: number[]
  methods: Record<number, QuickBooksBackupPaymentClassification>
}

export interface QuickBooksBackupConfigurationPlan {
  destination: string
  approval?: string
  created: number
  matched: number
  rows?: Array<{
    id: number
    kind: 'term' | 'method'
    name: string
    due_days: number
    classification?: QuickBooksBackupPaymentClassification
    action: 'create' | 'match' | 'conflict'
  }>
}

export interface QuickBooksBackupConfigurationApproval extends QuickBooksBackupConfigurationSelection {
  destination: string
  approval: string
}

export interface QuickBooksBackupChartReview {
  destination: string
  selected_ids?: number[]
  rows: Array<{
    id: number
    parent_id?: number
    number?: string
    name: string
    path: string
    type_code: number
    native_type?: string
    service_charge_id?: number
    interest_id?: number
    exclusion?: 'nonposting' | 'unknown_type' | 'ambiguous_chart' | 'unavailable_parent' | 'invalid_account'
  }>
}

export interface QuickBooksBackupChartSelection {
  fencing_token: number
  source_sha256: string
  selected_ids: number[]
}

export interface QuickBooksBackupChartPlan {
  destination: string
  approval?: string
  result: QuickBooksChartResult
}

export interface QuickBooksBackupChartApproval extends QuickBooksBackupChartSelection {
  destination: string
  approval: string
}

/** Serialized run state from ledger.QuickBooksMigrationRun. */
export interface QuickBooksRun {
  id: string
  mode: QuickBooksMode
  status: QuickBooksStatus
  conversion_date: string
  history_start_date?: string
  current_step: number
  step_key: string
  steps: string[]
  revision: number
  fencing_token: number
  open_invoices_use_original_date: boolean
  open_bills_use_original_date: boolean
  auto_create_accounts: boolean
  link_contact_names: boolean
  reconstruct_documents: boolean
  backup_chart_only?: boolean
  source_format?: QuickBooksSourceFormat | ''
  step_results: Record<string, QuickBooksStepResult>
  is_fresh: boolean
  started_at?: string
  completed_at?: string
}

/** PATCH .../run/setup body. Unknown keys are rejected by the server. */
export interface QuickBooksSetupPayload {
  mode?: QuickBooksMode
  conversion_date?: string
  history_start_date?: string
  open_invoices_use_original_date?: boolean
  open_bills_use_original_date?: boolean
  auto_create_accounts?: boolean
  link_contact_names?: boolean
  reconstruct_documents?: boolean
  backup_chart_only?: boolean
  source_format?: QuickBooksSourceFormat
}

export interface StartRunOptions {
  mode?: QuickBooksMode
  conversionDate?: string
}

export interface QuickBooksChartPreviewRow {
  row: number
  code: string
  name: string
  parent: string | null
  action: string
  /** The backup's own number when another account already holds it. */
  source_code?: string
}

export interface QuickBooksChartSummary {
  rows: number
  created: number
  skipped_existing: number
  linked_existing?: number
  would_create: number
  errors: number
}

/** What a restore that uses only the backup's accounts does to a starting account. */
export interface QuickBooksChartStarterRow {
  code: string
  name: string
  action: 'adopted' | 'removed' | 'kept'
  reason?: 'required' | 'in_use'
  backup_id?: number
  new_code?: string
  new_name?: string
}

export interface QuickBooksChartResult {
  format?: string
  is_dry_run: boolean
  preview_rows: QuickBooksChartPreviewRow[]
  errors: Diagnostic[]
  created_ids: number[]
  summary: QuickBooksChartSummary
  preview_truncated?: boolean
  errors_truncated?: boolean
  starter?: QuickBooksChartStarterRow[]
}

export interface QuickBooksTrialBalancePreviewRow {
  row: number
  code: string
  name: string
  debit: string
  credit: string
}

export interface QuickBooksTrialBalanceSummary {
  rows: number
  accepted: number
  total_debit_cents: number
  total_credit_cents: number
  plug_cents: number
}

export interface QuickBooksTrialBalanceResult {
  is_dry_run: boolean
  preview_rows: QuickBooksTrialBalancePreviewRow[]
  errors: Diagnostic[]
  created_ids: number[]
  summary: QuickBooksTrialBalanceSummary
}

export interface QuickBooksReplayPreviewRow {
  trans: string
  date: string
  type: string
  num: string
  name: string
  lines: number
  debit: string
  status: string
}

export interface QuickBooksReplaySummary {
  transactions: number
  committed: number
  skipped_duplicate: number
  skipped_zero: number
  lines: number
  unbalanced: number
  rounding_adjusted: number
  would_create_accounts: number
  ar_balance_cents: number
  ap_balance_cents: number
  date_min: string | null
  date_max: string | null
  documents_created: number
  unresolved_accounts: number
  unresolved_account_names: string[]
  unmatched_names: number
}

export interface QuickBooksReplayResult {
  is_dry_run: boolean
  preview_rows: QuickBooksReplayPreviewRow[]
  errors: Diagnostic[]
  created_ids: number[]
  summary: QuickBooksReplaySummary
  /** Set when the transactions come from a QuickBooks backup. */
  backup?: QuickBooksBackupReplaySummary
}

/** A backup transaction left out of the import, to enter by hand. */
export interface QuickBooksBackupUnresolvedTransaction {
  trans?: string
  date?: string
  type?: string
  num?: string
  name?: string
  lines: number
  amount_cents: number
  reason: 'unreadable' | 'account_not_restored'
  accounts?: string[]
}

export interface QuickBooksBackupReplaySummary {
  unresolved: QuickBooksBackupUnresolvedTransaction[]
  unresolved_total: number
  unresolved_by_reason?: Partial<Record<QuickBooksBackupUnresolvedTransaction['reason'], number>>
  nonposting: number
  unlinked_names: number
}

export interface QuickBooksBackupHistoryRequest {
  fencing_token: number
  source_sha256: string
  approval?: string
  destination?: string
  accept_missing_accounts?: boolean
}

export interface QuickBooksBackupHistoryPlan {
  approval?: string
  destination: string
  types: Array<{ type: string; transactions: number }>
  result: QuickBooksReplayResult
}

export type QuickBooksBackupOpenItemsSide = 'receivables' | 'payables'

export interface QuickBooksBackupOpenItemsRequest {
  fencing_token: number
  source_sha256: string
  approval?: string
  destination?: string
}

export interface QuickBooksBackupOpenItem {
  kind: 'invoice' | 'credit_memo' | 'bill' | 'vendor_credit'
  name: string
  number: string
  reference?: string
  date: string
  due_date?: string
  amount_cents: number
  status: 'ready' | 'imported' | 'unresolved'
  reason?: string
  /** One item that carries a name's whole balance, dated the conversion date. */
  balance_forward?: boolean
}

export interface QuickBooksBackupOpenItemsPlan {
  side: QuickBooksBackupOpenItemsSide
  destination: string
  approval?: string
  conversion_date: string
  use_original_dates: boolean
  ready: { documents: number; document_cents: number; credits: number; credit_cents: number }
  imported: number
  unresolved: number
  items: QuickBooksBackupOpenItem[]
  items_total: number
  errors: Diagnostic[]
  created: number
  /** The backup's control-account balance; items_cents is what the items add up to, credits negative. */
  control_cents: number
  items_cents: number
  /** Posted to the control accounts without a name, so no item carries it. */
  unassigned_cents: number
  balance_forward: number
}

/**
 * Shape returned by the list-steps (subledger) upload routes. Step-specific
 * summary counts stay open-ended, so the wizard renders them generically.
 */
export interface QuickBooksSubledgerResult {
  is_dry_run: boolean
  preview_rows: Array<Record<string, unknown>>
  errors: Diagnostic[]
  created_ids?: number[]
  summary?: Record<string, unknown>
}

export interface ControlAccountRole {
  key: string
  label: string
  description: string
  subtype: string
  match_strategy: string
  required_name?: string
  accepted_names?: string[]
}

export interface AccountSummary {
  id: number
  parent_id: number
  code: string
  name: string
  type: string
  subtype: string
  normal_balance: string
  description: string
  active: boolean
  system: boolean
  balance_cents: number
  updated: string
}

/** GET/PUT .../control-accounts; mapping values are null when unassigned. */
export interface ControlAccountsState {
  roles: ControlAccountRole[]
  mapping: Record<string, AccountSummary | null>
  candidates: AccountSummary[]
}

export interface AbandonRunResult {
  run: QuickBooksRun
  removed_journal_entries: number
}

export interface RollbackResult {
  removed_journal_entries: number
}

export interface GeneralLedgerUploadOptions {
  files: File[]
  accountTypesFile?: File | null
  sourceFormat?: QuickBooksSourceFormat
  autoCreateAccounts?: boolean
  linkContactNames?: boolean
  reconstructDocuments?: boolean
}

export interface DownloadedTemplate {
  blob: Blob
  filename: string
}

export interface QuickBooksApi {
  startOrResumeRun(slug: string, opts?: StartRunOptions): Promise<QuickBooksRun>
  updateSetup(slug: string, payload: QuickBooksSetupPayload): Promise<QuickBooksRun>
  jumpToStep(slug: string, step: number): Promise<QuickBooksRun>
  skipStep(slug: string, step: string): Promise<QuickBooksRun>
  finalizeRun(slug: string, lockBooks: boolean): Promise<QuickBooksRun>
  abandonRun(slug: string): Promise<AbandonRunResult>
  rollbackFullHistory(slug: string): Promise<RollbackResult>
  getBackupInspection(slug: string, runID: string): Promise<QuickBooksBackupInspection | null>
  inspectBackup(slug: string, runID: string, fence: number, file: File): Promise<QuickBooksBackupInspection>
  dismissBackupInspection(slug: string, runID: string, id: string): Promise<void>
  retryBackupInspection(slug: string, runID: string, id: string): Promise<void>
  reviewBackupChart(slug: string, runID: string, id: string): Promise<QuickBooksBackupChartReview>
  previewBackupChart(slug: string, runID: string, id: string, selection: QuickBooksBackupChartSelection): Promise<QuickBooksBackupChartPlan>
  commitBackupChart(slug: string, runID: string, id: string, approval: QuickBooksBackupChartApproval): Promise<QuickBooksChartSummary>
  previewBackupHistory(slug: string, runID: string, id: string, request: QuickBooksBackupHistoryRequest): Promise<QuickBooksBackupHistoryPlan>
  commitBackupHistory(slug: string, runID: string, id: string, request: QuickBooksBackupHistoryRequest): Promise<QuickBooksJob>
  restoreBackupOpenItems(slug: string, runID: string, id: string, side: QuickBooksBackupOpenItemsSide, mode: 'preview' | 'commit',
    request: QuickBooksBackupOpenItemsRequest): Promise<QuickBooksBackupOpenItemsPlan>
  previewBackupConfiguration(slug: string, runID: string, id: string, selection: QuickBooksBackupConfigurationSelection): Promise<QuickBooksBackupConfigurationPlan>
  commitBackupConfiguration(slug: string, runID: string, id: string, approval: QuickBooksBackupConfigurationApproval): Promise<QuickBooksBackupConfigurationPlan>
  templateUrl(slug: string, step: string): string
  downloadTemplate(slug: string, step: string): Promise<DownloadedTemplate>
  uploadChart(slug: string, mode: QuickBooksUploadMode, file: File): Promise<QuickBooksChartResult>
  getControlAccounts(slug: string): Promise<ControlAccountsState>
  saveControlAccounts(slug: string, mapping: Record<string, number>): Promise<ControlAccountsState>
  uploadGeneralLedger(
    slug: string,
    mode: QuickBooksUploadMode,
    opts: GeneralLedgerUploadOptions,
  ): Promise<QuickBooksReplayResult>
  startGeneralLedgerReplay(
    slug: string,
    opts: GeneralLedgerUploadOptions,
  ): Promise<QuickBooksJob>
  getReplayJob(slug: string, id: string): Promise<QuickBooksJob>
  cancelReplayJob(slug: string, id: string): Promise<QuickBooksJob>
  uploadTrialBalance(
    slug: string,
    mode: QuickBooksUploadMode,
    conversionDate: string,
    file: File,
  ): Promise<QuickBooksTrialBalanceResult>
  uploadSubledgerStep(
    slug: string,
    step: string,
    mode: QuickBooksUploadMode,
    formData: FormData,
  ): Promise<QuickBooksSubledgerResult>
}

export interface QuickBooksApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class QuickBooksApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'QuickBooksApiError'
    this.status = status
    this.payload = payload
  }
}

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/import-from-quickbooks`
}

function generalLedgerForm(opts: GeneralLedgerUploadOptions): FormData {
  const form = new FormData()
  for (const file of opts.files) {
    form.append('files', file)
  }
  if (opts.accountTypesFile) {
    form.append('account_types_file', opts.accountTypesFile)
  }
  form.append('source_format', opts.sourceFormat ?? 'csv')
  form.append('auto_create_accounts', opts.autoCreateAccounts ? '1' : '0')
  form.append('link_contact_names', opts.linkContactNames === false ? '0' : '1')
  form.append('reconstruct_documents', opts.reconstructDocuments ? '1' : '0')
  return form
}

export function createQuickBooksApi(options: QuickBooksApiOptions = {}): QuickBooksApi {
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
      throw new QuickBooksApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new QuickBooksApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown): Promise<T> {
    return request<T>(path, {
      method,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function backupPath(slug: string, runID: string): string {
    return `${companyBase(slug)}/run/${encodeURIComponent(runID)}/backup`
  }

  return {
    startOrResumeRun(slug, opts = {}) {
      const query = new URLSearchParams()
      if (opts.mode) {
        query.set('mode', opts.mode)
      }
      if (opts.conversionDate) {
        query.set('conversion_date', opts.conversionDate)
      }
      const suffix = query.toString()
      return request<QuickBooksRun>(`${companyBase(slug)}/run${suffix ? `?${suffix}` : ''}`)
    },

    updateSetup(slug, payload) {
      return json<QuickBooksRun>(`${companyBase(slug)}/run/setup`, 'PATCH', payload)
    },

    jumpToStep(slug, step) {
      return json<QuickBooksRun>(`${companyBase(slug)}/run/step`, 'POST', { step })
    },

    skipStep(slug, step) {
      return json<QuickBooksRun>(`${companyBase(slug)}/run/skip`, 'POST', { step })
    },

    finalizeRun(slug, lockBooks) {
      return json<QuickBooksRun>(`${companyBase(slug)}/run/finalize`, 'POST', { lock_books: lockBooks })
    },

    abandonRun(slug) {
      return json<AbandonRunResult>(`${companyBase(slug)}/run/abandon`, 'POST')
    },

    rollbackFullHistory(slug) {
      return json<RollbackResult>(`${companyBase(slug)}/run/rollback`, 'POST')
    },

    async getBackupInspection(slug, runID) {
      const { inspection } = await request<{ inspection: QuickBooksBackupInspection | null }>(backupPath(slug, runID))
      return inspection
    },

    inspectBackup(slug, runID, fence, file) {
      const form = new FormData()
      form.append('file', file)
      form.append('fencing_token', String(fence))
      return request<QuickBooksBackupInspection>(backupPath(slug, runID), { method: 'POST', body: form })
    },

    dismissBackupInspection(slug, runID, id) {
      return request<void>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}`, { method: 'DELETE' })
    },

    retryBackupInspection(slug, runID, id) {
      return json<void>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/retry`, 'POST')
    },

    reviewBackupChart(slug, runID, id) {
      return request<QuickBooksBackupChartReview>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/chart`)
    },

    previewBackupChart(slug, runID, id, selection) {
      return json<QuickBooksBackupChartPlan>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/chart/preview`, 'POST', selection)
    },

    commitBackupChart(slug, runID, id, approval) {
      return json<QuickBooksChartSummary>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/chart/commit`, 'POST', approval)
    },

    previewBackupHistory(slug, runID, id, request) {
      return json<QuickBooksBackupHistoryPlan>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/history/preview`, 'POST', request)
    },

    commitBackupHistory(slug, runID, id, request) {
      return json<QuickBooksJob>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/history/commit`, 'POST', request)
    },

    restoreBackupOpenItems(slug, runID, id, side, mode, request) {
      return json<QuickBooksBackupOpenItemsPlan>(
        `${backupPath(slug, runID)}/${encodeURIComponent(id)}/open/${side}/${mode}`, 'POST', request)
    },

    previewBackupConfiguration(slug, runID, id, selection) {
      return json<QuickBooksBackupConfigurationPlan>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/configuration/preview`, 'POST', selection)
    },

    commitBackupConfiguration(slug, runID, id, approval) {
      return json<QuickBooksBackupConfigurationPlan>(`${backupPath(slug, runID)}/${encodeURIComponent(id)}/configuration/commit`, 'POST', approval)
    },

    templateUrl(slug, step) {
      return `${companyBase(slug)}/templates/${encodeURIComponent(step)}`
    },

    async downloadTemplate(slug, step) {
      const headers = new Headers()
      headers.set('Accept', 'text/csv, application/json')
      const token = staffToken()
      if (token) {
        headers.set('Authorization', `Bearer ${token}`)
      }
      const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
      let response: Response
      try {
        response = await fetchImpl(`${baseURL}${companyBase(slug)}/templates/${encodeURIComponent(step)}`, {
          method: 'GET',
          headers,
        })
      } catch {
        throw new QuickBooksApiError(0, 'network')
      }
      if (!response.ok) {
        const payload = await readPayload(response)
        throw new QuickBooksApiError(response.status, errorMessage(payload, response.status), payload)
      }
      const disposition = response.headers.get('Content-Disposition') ?? ''
      const filename =
        disposition.match(/filename="([^"]+)"/)?.[1] ??
        disposition.match(/filename=([^;\s]+)/)?.[1] ??
        `qb-import-${step}-template.csv`
      return {
        blob: await response.blob(),
        filename,
      }
    },

    uploadChart(slug, mode, file) {
      const form = new FormData()
      form.append('file', file)
      return request<QuickBooksChartResult>(`${companyBase(slug)}/chart/${mode}`, {
        method: 'POST',
        body: form,
      })
    },

    getControlAccounts(slug) {
      return request<ControlAccountsState>(`${companyBase(slug)}/control-accounts`)
    },

    saveControlAccounts(slug, mapping) {
      return json<ControlAccountsState>(`${companyBase(slug)}/control-accounts`, 'PUT', { mapping })
    },

    uploadGeneralLedger(slug, mode, opts) {
      return request<QuickBooksReplayResult>(`${companyBase(slug)}/general-ledger/${mode}`, {
        method: 'POST',
        body: generalLedgerForm(opts),
      })
    },

    startGeneralLedgerReplay(slug, opts) {
      return request<QuickBooksJob>(`${companyBase(slug)}/general-ledger/commit`, {
        method: 'POST',
        body: generalLedgerForm(opts),
      })
    },

    getReplayJob(slug, id) {
      return request<QuickBooksJob>(
        `${companyBase(slug)}/general-ledger/jobs/${encodeURIComponent(id)}`,
      )
    },

    cancelReplayJob(slug, id) {
      return request<QuickBooksJob>(
        `${companyBase(slug)}/general-ledger/jobs/${encodeURIComponent(id)}/cancel`,
        { method: 'POST' },
      )
    },

    uploadTrialBalance(slug, mode, conversionDate, file) {
      const form = new FormData()
      form.append('conversion_date', conversionDate)
      form.append('file', file)
      return request<QuickBooksTrialBalanceResult>(`${companyBase(slug)}/trial-balance/${mode}`, {
        method: 'POST',
        body: form,
      })
    },

    uploadSubledgerStep(slug, step, mode, formData) {
      return request<QuickBooksSubledgerResult>(
        `${companyBase(slug)}/${encodeURIComponent(step)}/${mode}`,
        { method: 'POST', body: formData },
      )
    },
  }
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
  return `QuickBooks import request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const quickBooksApi: QuickBooksApi = createQuickBooksApi()
