// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type DOMWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { en } from '@/i18n/en'
import {
  QuickBooksApiError,
  type ControlAccountsState,
  type QuickBooksApi,
  type QuickBooksBackupInspection,
  type QuickBooksBackupOpenItemsPlan,
  type QuickBooksChartResult,
  type QuickBooksJob,
  type QuickBooksReplayResult,
  type QuickBooksRun,
  type QuickBooksSetupPayload,
  type StartRunOptions,
} from '@/quickbooks/api'
import { backupDirectoryApi, type BackupDirectoryReview } from '@/quickbooks/backupDirectoryApi'
import { stepsForMode } from '@/quickbooks/wizard'
import QuickBooksImportView from './QuickBooksImportView.vue'

afterEach(() => {
  vi.useRealTimers()
  vi.clearAllMocks()
})

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function makeRun(overrides: Partial<QuickBooksRun> = {}): QuickBooksRun {
  const mode = overrides.mode ?? 'opening_balance'
  return {
    id: 'run-1',
    mode,
    status: 'in_progress',
    conversion_date: '2025-12-31',
    history_start_date: '',
    current_step: 1,
    step_key: 'setup',
    steps: [...stepsForMode(mode)],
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
    ...overrides,
  }
}

const CHART_PREVIEW: QuickBooksChartResult = {
  is_dry_run: true,
  preview_rows: [
    { row: 1, code: '1000', name: 'Cash', parent: null, action: 'create' },
    { row: 2, code: '1010', name: 'Chequing', parent: 'Cash', action: 'skip (exists)' },
  ],
  errors: [{ row: 3, message: 'Unknown subtype "mystery".' }],
  created_ids: [],
  summary: { rows: 3, created: 0, skipped_existing: 1, would_create: 1, errors: 1 },
}

const CHART_COMMIT: QuickBooksChartResult = {
  ...CHART_PREVIEW,
  is_dry_run: false,
  created_ids: [7],
}

const REPLAY_PREVIEW: QuickBooksReplayResult = {
  is_dry_run: true,
  preview_rows: [
    { trans: 'T1', date: '2024-01-02', type: 'Journal', num: '1', name: 'Ada', lines: 2, debit: '100.00', status: 'ok' },
  ],
  errors: [],
  created_ids: [],
  summary: {
    transactions: 1,
    committed: 0,
    skipped_duplicate: 0,
    skipped_zero: 0,
    lines: 2,
    unbalanced: 0,
    rounding_adjusted: 0,
    would_create_accounts: 0,
    ar_balance_cents: 0,
    ap_balance_cents: 0,
    date_min: '2024-01-02',
    date_max: '2024-01-02',
    documents_created: 0,
    unresolved_accounts: 0,
    unresolved_account_names: [],
    unmatched_names: 0,
  },
}

function job(id: string, status: QuickBooksJob['status'], done = 0, total = 0): QuickBooksJob {
  return {
    id,
    run_id: 'run-1',
    kind: 'quickbooks_full_history_replay',
    status,
    fencing_token: 0,
    progress_total: total,
    progress_done: done,
    attempts: status === 'queued' ? 0 : 1,
    max_attempts: 3,
    last_error: '',
    created: '2026-01-01T00:00:00Z',
    updated: '2026-01-01T00:00:00Z',
  }
}

function account(id: number, code: string, name: string, subtype: string) {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type: 'asset',
    subtype,
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ROLE_KEYS = [
  'accounts_receivable',
  'accounts_payable',
  'undeposited_funds',
  'tax_payable',
  'employee_reimbursements',
  'inventory',
  'cogs',
  'retained_earnings',
  'opening_balance_equity',
]

function controlState(): ControlAccountsState {
  const receivable = account(1, '1100', 'Accounts Receivable', 'accounts_receivable')
  const trade = account(2, '1110', 'Trade Receivables', 'accounts_receivable')
  const payable = account(3, '2000', 'Accounts Payable', 'accounts_payable')
  return {
    roles: ROLE_KEYS.map((key) => ({
      key,
      label: key.replace(/_/g, ' '),
      description: `${key} role`,
      subtype: 'x',
      match_strategy: 'is_system',
    })),
    mapping: Object.fromEntries(ROLE_KEYS.map((key) => [key, receivable])),
    candidates: [receivable, trade, payable],
  }
}

interface FakeOptions {
  run?: Partial<QuickBooksRun>
  chart?: QuickBooksChartResult
  replay?: QuickBooksReplayResult
  control?: ControlAccountsState
  replayJobs?: QuickBooksJob[]
}

function makeFakeApi(options: FakeOptions = {}) {
  let state = makeRun(options.run)
  const chart = options.chart ?? CHART_PREVIEW
  const replay = options.replay ?? REPLAY_PREVIEW
  const control = options.control ?? controlState()
  const replayJobs = [...(options.replayJobs ?? [])]
  let replayJobIndex = 0
  function nextReplayJob(): QuickBooksJob {
    const index = Math.min(replayJobIndex, replayJobs.length - 1)
    const next = replayJobs[index]
    replayJobIndex++
    return clone(next ?? job('job-1', 'completed'))
  }

  function commit(step: string): QuickBooksRun {
    state = {
      ...state,
      step_results: {
        ...state.step_results,
        [step]: { committed_at: '2026-01-01T00:00:00Z' },
      },
    }
    return state
  }

  function applySetup(payload: QuickBooksSetupPayload): QuickBooksRun {
    const next: QuickBooksRun = { ...state }
    if (payload.mode && payload.mode !== state.mode) {
      next.mode = payload.mode
      next.steps = [...stepsForMode(payload.mode)]
      next.current_step = 1
      next.step_results = {}
    }
    if (payload.conversion_date !== undefined) next.conversion_date = payload.conversion_date
    if (payload.history_start_date !== undefined) next.history_start_date = payload.history_start_date
    if (payload.open_invoices_use_original_date !== undefined) {
      next.open_invoices_use_original_date = payload.open_invoices_use_original_date
    }
    if (payload.open_bills_use_original_date !== undefined) {
      next.open_bills_use_original_date = payload.open_bills_use_original_date
    }
    if (payload.auto_create_accounts !== undefined) next.auto_create_accounts = payload.auto_create_accounts
    if (payload.link_contact_names !== undefined) next.link_contact_names = payload.link_contact_names
    if (payload.reconstruct_documents !== undefined) {
      next.reconstruct_documents = payload.reconstruct_documents
    }
    if (payload.source_format !== undefined) next.source_format = payload.source_format
    state = next
    return state
  }

  const api: QuickBooksApi = {
    startOrResumeRun: vi.fn(async (_slug: string, opts?: StartRunOptions) => {
      if (opts?.mode && state.is_fresh && opts.mode !== state.mode) {
        state = {
          ...state,
          mode: opts.mode,
          steps: [...stepsForMode(opts.mode)],
          current_step: 1,
        }
      }
      return clone(state)
    }),

    updateSetup: vi.fn(async (_slug: string, payload: QuickBooksSetupPayload) => clone(applySetup(payload))),

    jumpToStep: vi.fn(async (_slug: string, step: number) => {
      state = { ...state, current_step: Math.min(Math.max(step, 1), state.steps.length) }
      return clone(state)
    }),

    skipStep: vi.fn(async (_slug: string, step: string) => {
      const results = {
        ...state.step_results,
        [step]: { skipped: true, skipped_at: '2026-01-01T00:00:00Z' },
      }
      const index = state.steps.indexOf(step)
      state = {
        ...state,
        step_results: results,
        current_step: Math.min(index + 2, state.steps.length),
      }
      return clone(state)
    }),

    finalizeRun: vi.fn(async (_slug: string) => {
      state = { ...state, status: 'completed' }
      return clone(state)
    }),

    abandonRun: vi.fn(async () => ({ run: clone(state), removed_journal_entries: 0 })),

    rollbackFullHistory: vi.fn(async () => ({ removed_journal_entries: 4 })),

    getBackupInspection: vi.fn(async (): Promise<QuickBooksBackupInspection | null> => null),
    inspectBackup: vi.fn(async () => ({ ...job('backup-1', 'queued'), result: undefined })),
    dismissBackupInspection: vi.fn(async () => undefined),
    retryBackupInspection: vi.fn(async () => undefined),
    reviewBackupChart: vi.fn(async () => ({ destination: 'Acme', rows: [] })),
    previewBackupChart: vi.fn(async () => { throw new Error('Unexpected backup chart preview') }),
    commitBackupChart: vi.fn(async () => { throw new Error('Unexpected backup chart commit') }),
    previewBackupHistory: vi.fn(async () => { throw new Error('Unexpected backup history preview') }),
    commitBackupHistory: vi.fn(async () => { throw new Error('Unexpected backup history import') }),
    restoreBackupOpenItems: vi.fn(async (): Promise<QuickBooksBackupOpenItemsPlan> => { throw new Error('Unexpected backup open item import') }),
    previewBackupConfiguration: vi.fn(async () => { throw new Error('Unexpected backup payment preview') }),
    commitBackupConfiguration: vi.fn(async () => { throw new Error('Unexpected backup payment commit') }),

    templateUrl: (slug: string, step: string) =>
      `/api/lineledger/companies/${slug}/import-from-quickbooks/templates/${step}`,

    downloadTemplate: vi.fn(async (_slug: string, step: string) => ({
      blob: new Blob(['code,name,subtype\n'], { type: 'text/csv' }),
      filename: `qb-import-${step}-template.csv`,
    })),

    uploadChart: vi.fn(async (_slug: string, mode: 'preview' | 'commit') => {
      if (mode === 'commit') {
        commit('chart_of_accounts')
        return clone(CHART_COMMIT)
      }
      return clone(chart)
    }),

    getControlAccounts: vi.fn(async () => clone(control)),

    saveControlAccounts: vi.fn(async () => clone(control)),

    uploadGeneralLedger: vi.fn(async (_slug: string, mode: 'preview' | 'commit') => {
      if (mode === 'commit') {
        commit('general_ledger')
        return clone({ ...replay, is_dry_run: false })
      }
      return clone(replay)
    }),

    startGeneralLedgerReplay: vi.fn(async () => {
      commit('general_ledger')
      return nextReplayJob()
    }),

    getReplayJob: vi.fn(async () => nextReplayJob()),

    cancelReplayJob: vi.fn(async () => clone(job('job-1', 'canceled'))),

    uploadTrialBalance: vi.fn(async () => ({
      is_dry_run: true,
      preview_rows: [{ row: 1, code: '1000', name: 'Cash', debit: '10.00', credit: '0.00' }],
      errors: [],
      created_ids: [],
      summary: { rows: 1, accepted: 1, total_debit_cents: 1000, total_credit_cents: 0, plug_cents: 1000 },
    })),

    uploadSubledgerStep: vi.fn(async () => ({
      is_dry_run: true,
      preview_rows: [{ row: 1, name: 'Example' }],
      errors: [],
      created_ids: [],
      summary: { rows: 1, accepted: 1 },
    })),
  }

  return { api, getRun: () => state }
}

async function mountView(api: QuickBooksApi, path = '/acme/import-from-quickbooks') {
  const router: Router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/:company/import-from-quickbooks',
        name: 'quickbooks-import',
        component: QuickBooksImportView,
      },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(QuickBooksImportView, {
    props: { api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

function navButtons(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper']) {
  return wrapper.findAll('[data-testid="step-nav"] button')
}

async function selectFiles(
  input: Omit<DOMWrapper<HTMLInputElement>, 'exists'>,
  files: File[],
): Promise<void> {
  Object.defineProperty(input.element, 'files', { configurable: true, value: files })
  await input.trigger('change')
}

describe('QuickBooksImportView', () => {
  it('starts in opening balances and resumes from the persisted current step', async () => {
    const first = makeFakeApi()
    const started = await mountView(first.api)

    expect(first.api.startOrResumeRun).toHaveBeenCalledWith('acme', { mode: undefined })
    expect(navButtons(started.wrapper)).toHaveLength(12)
    expect(started.wrapper.get('h2').text()).toBe('Setup')

    const resumedApi = makeFakeApi({ run: { current_step: 4, step_key: 'customers' } }).api
    const resumed = await mountView(resumedApi)

    expect(resumed.wrapper.get('h2').text()).toBe('Customers')
    expect(resumed.wrapper.text()).toContain('Resumed at Customers.')
  })

  it('inspects one backup and keeps IIF replay available', async () => {
    const fake = makeFakeApi({ run: { mode: 'full_history', fencing_token: 4 } })
    const { wrapper } = await mountView(fake.api)
    await wrapper.get('#quickbooks-setup-source').setValue('backup')
    const file = new File(['synthetic'], 'sample.qbb')
    await selectFiles(wrapper.get<HTMLInputElement>('#quickbooks-backup'), [file])
    await wrapper.get('form:has(#quickbooks-backup)').trigger('submit')
    await flushPromises()

    expect(fake.api.inspectBackup).toHaveBeenCalledWith('acme', 'run-1', 4, file)
    expect(wrapper.text()).toContain(en.quickbooksBackupQueued)
    expect(wrapper.text()).toContain(en.quickbooksBackupExports)

    await wrapper.get('#source-format').setValue('iif')
    await wrapper.get('[data-testid="save-setup"]').trigger('submit')
    await flushPromises()
    expect(fake.api.updateSetup).toHaveBeenCalledWith('acme', expect.objectContaining({ source_format: 'iif' }))
    expect(wrapper.get('h2').text()).toBe(en.quickbooksStepChart)
    expect(fake.api.uploadGeneralLedger).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('resumes a queued inspection after reload and can cancel it', async () => {
    const fake = makeFakeApi()
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'queued'), result: undefined })
    const { wrapper } = await mountView(fake.api)

    expect(fake.api.getBackupInspection).toHaveBeenCalledWith('acme', 'run-1')
    expect(wrapper.text()).toContain(en.quickbooksBackupQueued)
    await wrapper.findAll('button').find((button) => button.text() === en.quickbooksBackupCancel)!.trigger('click')
    await flushPromises()
    expect(fake.api.dismissBackupInspection).toHaveBeenCalledWith('acme', 'run-1', 'backup-1')
    expect(wrapper.text()).not.toContain(en.quickbooksBackupQueued)
    wrapper.unmount()
  })

  it('polls an active inspection and retries a failed attempt', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const fake = makeFakeApi()
    const queued = { ...job('backup-1', 'queued'), result: undefined }
    vi.mocked(fake.api.getBackupInspection)
      .mockResolvedValueOnce(queued)
      .mockResolvedValueOnce({ ...queued, status: 'failed' })
      .mockResolvedValueOnce(queued)
    const { wrapper } = await mountView(fake.api)

    await vi.advanceTimersByTimeAsync(1500)
    await flushPromises()
    expect(wrapper.text()).toContain(en.quickbooksBackupFailed)
    await wrapper.findAll('button').find((button) => button.text() === en.quickbooksBackupRetry)!.trigger('click')
    await flushPromises()
    expect(fake.api.retryBackupInspection).toHaveBeenCalledWith('acme', 'run-1', 'backup-1')
    expect(wrapper.text()).toContain(en.quickbooksBackupQueued)
    wrapper.unmount()
  })

  it('shows a saved unsupported format with an export path after reload', async () => {
    const fake = makeFakeApi()
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: { format: 'compound_file', diagnostic: 'unsupported_backup', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v2', compressed_bytes: 8, chart_diagnostic: 'chart_unavailable' },
    })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.text()).toContain(en.quickbooksBackupFormat_compound_file)
    expect(wrapper.text()).toContain(en.quickbooksBackupDiagnostic_unsupported_backup)
    expect(wrapper.text()).toContain(en.quickbooksBackupIdentitySeparate)
    expect(wrapper.text()).toContain(en.quickbooksBackupChartDiagnostic_chart_unavailable)
    expect(wrapper.get('[data-testid="save-setup"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('shows the saved read-only backup chart with the full account paths and exact total', async () => {
    const fake = makeFakeApi()
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v2', compressed_bytes: 500,
        chart: {
          total_rows: 250,
          preview_rows: [
            { number: '05001', full_name: 'Expenses', native_type: 'EXP', type_code: 12 },
            { number: '05001.1', full_name: 'Expenses:Supplies', native_type: 'EXP', type_code: 12 },
            { full_name: 'Expenses:Heading', native_type: 'NONPOSTING', type_code: 15 },
            { full_name: 'Unverified', type_code: 4 },
          ],
        },
      },
    })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.text()).toContain('Showing 4 of 250 decoded accounts.')
    expect(wrapper.text()).toContain(en.quickbooksBackupChartReadOnly)
    const rows = wrapper.get('table[aria-labelledby="quickbooks-backup-chart"]').findAll('tbody tr')
    expect(rows.map((row) => row.findAll('td').map((cell) => cell.text()))).toEqual([
      ['05001', 'Expenses', en.quickbooksNativeType_EXP],
      ['05001.1', 'Expenses:Supplies', en.quickbooksNativeType_EXP],
      [en.quickbooksBackupChartNoNumber, 'Expenses:Heading', en.quickbooksNativeType_NONPOSTING],
      [en.quickbooksBackupChartNoNumber, 'Unverified', 'Unknown type (code 4)'],
    ])
    expect((wrapper.get('#quickbooks-backup-chart').element.closest('details') as HTMLDetailsElement).open).toBe(false)
    expect(wrapper.text()).not.toContain(en.quickbooksBackupIdentitySeparate)
    expect(rows[0].findAll('td')[0].classes()).toContain('whitespace-nowrap')
    expect(rows[0].findAll('td')[1].classes()).toContain('break-words')
    expect(wrapper.get('[data-testid="save-setup"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('shows the verified backup names and class preview', async () => {
    const fake = makeFakeApi()
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v4', compressed_bytes: 500,
        directory: {
          contacts: [{ id: 3, role: 'job', name: 'Test Customer:Remodel' }],
          classes: [{ id: 4, name: 'Consulting' }],
          totals: { job: 1, class: 1 },
        },
      },
    })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.text()).toContain('Showing 2 of 2 decoded records.')
    expect(wrapper.text()).toContain('Test Customer:Remodel')
    expect(wrapper.text()).toContain('Consulting')
    wrapper.unmount()
  })

  it('offers directory restore on Setup and ignores a review for a different source', async () => {
    const row = { role: 'job' as const, id: 3, name: 'Test Customer:Remodel', action: 'eligible' }
    const mismatched: BackupDirectoryReview = {
      source_sha256: 'other', fencing_token: 9, decoder: 'legacy-qbb-v4',
      scope: 'decoded_names_and_relationships', native_active_status: 'unknown',
      selection_limit: 3, truncated: false,
      shown_totals: { job: 1 }, decoded_totals: { job: 1 }, rows: [row],
    }
    const current: BackupDirectoryReview = { ...mismatched, source_sha256: 'synthetic', fencing_token: 4 }
    const approval = 'a'.repeat(64)
    const reviewDirectory = vi.spyOn(backupDirectoryApi, 'review')
      .mockResolvedValueOnce(mismatched)
      .mockResolvedValueOnce(current)
    const previewDirectory = vi.spyOn(backupDirectoryApi, 'preview').mockResolvedValue({
      destination: 'Acme', created: 0, matched: 0, approval,
      rows: [{ ...row, action: 'match' }],
    })
    const commitDirectory = vi.spyOn(backupDirectoryApi, 'commit').mockResolvedValue({
      destination: 'Acme', created: 1, matched: 2,
    })
    const directory = {
      contacts: [{ id: 3, role: 'job' as const, name: 'Test Customer:Remodel' }],
      classes: [{ id: 4, name: 'Consulting' }],
      totals: { job: 1, class: 1 },
    }
    const result = {
      format: 'legacy_binary_qbb' as const, diagnostic: 'legacy_header_validated' as const,
      source_sha256: 'synthetic', decoder: 'legacy-qbb-v4', compressed_bytes: 500, directory,
    }
    const button = (section: { findAll(selector: string): DOMWrapper<Element>[] }, label: string) => {
      const match = section.findAll('button').find((entry) => entry.text() === label)
      if (!match) throw new Error(`Missing button: ${label}`)
      return match
    }
    try {
      const setup = makeFakeApi({ run: { fencing_token: 4 } })
      vi.mocked(setup.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'completed'), result })
      const mounted = await mountView(setup.api)
      const section = mounted.wrapper.getComponent({ name: 'BackupDirectoryRestore' })
      expect(section.props()).toMatchObject({
        slug: 'acme', runId: 'run-1', jobId: 'backup-1', fence: 4, sourceHash: 'synthetic',
      })
      await button(section, en.quickbooksBackupDirectoryReview).trigger('click')
      await flushPromises()
      expect(reviewDirectory).toHaveBeenCalledWith({ slug: 'acme', runId: 'run-1', jobId: 'backup-1' })
      expect(section.text()).toContain(en.quickbooksBackupDirectorySourceChanged)
      expect(section.text()).not.toContain(en.quickbooksBackupDirectoryApply)
      await button(section, en.quickbooksBackupDirectoryRetryReview).trigger('click')
      await flushPromises()
      await section.get('input[aria-label="Select Test Customer:Remodel (Job #3)"]').setValue(true)
      await button(section, en.quickbooksBackupDirectoryPreviewSelection).trigger('click')
      await flushPromises()
      const selection = {
        source_sha256: 'synthetic', fencing_token: 4,
        selected: [{ role: 'job', id: 3 }], create_as_active: false,
      }
      expect(previewDirectory).toHaveBeenCalledWith(
        { slug: 'acme', runId: 'run-1', jobId: 'backup-1' }, selection,
      )
      await section.get('label input[type="checkbox"]').setValue(true)
      await button(section, en.quickbooksBackupDirectoryApply).trigger('click')
      await flushPromises()
      expect(commitDirectory).toHaveBeenCalledWith(
        { slug: 'acme', runId: 'run-1', jobId: 'backup-1' },
        { ...selection, destination: 'Acme', approval },
      )
      const receipt = 'Directory restore applied to Acme. Created 1 active records and matched 2 existing records.'
      const statuses = mounted.wrapper.findAll('[role="status"]').filter((node) => node.text().includes(receipt))
      expect(statuses).toHaveLength(2)
      mounted.wrapper.unmount()

      const customers = makeFakeApi({ run: { current_step: 4, fencing_token: 4 } })
      vi.mocked(customers.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'completed'), result })
      const customerStep = await mountView(customers.api)
      // The Customers step restores the customers and jobs itself.
      const customerRestore = customerStep.wrapper.getComponent({ name: 'BackupDirectoryRestore' })
      expect(customerRestore.props()).toMatchObject({ jobId: 'backup-1', fence: 4, sourceHash: 'synthetic', roles: ['customer', 'job'] })
      expect(customerStep.wrapper.findComponent({ name: 'BackupDirectoryPreview' }).exists()).toBe(false)
      expect(customerStep.wrapper.findComponent({ name: 'BackupOpenBalances' }).exists()).toBe(false)
      customerStep.wrapper.unmount()
    } finally {
      reviewDirectory.mockRestore()
      previewDirectory.mockRestore()
      commitDirectory.mockRestore()
    }
  })

  it.each([1, 6])('shows the backup journal preview on full-history step %i', async (current_step) => {
    const fake = makeFakeApi({ run: { mode: 'full_history', current_step } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v5', compressed_bytes: 500,
        coverage: [{ class: 'transactions_splits', status: 'preview', candidate_records: 3 }],
        journal: {
          splits: {
            candidate_records: 3, opaque_records: 0, invalid_records: 1,
            decoded_groups: 1, decoded_splits: 2,
            posting_groups: 0, nonposting_groups: 1, unresolved_groups: 0,
            groups: [{
              id: 100, date: '2024-01-01', classification: 'nonposting', split_count: 2,
              splits: [
                { id: 101, account_id: 5, account_native_type: 'NONPOSTING', account_name: 'Heading', cents: 129 },
                { id: 99, account_id: 1, account_name: 'Bank', cents: -129 },
              ],
            }],
          },
          applications: {
            candidate_records: 4, opaque_records: 0, invalid_records: 0, reciprocal_pairs: 2,
            unclassified_pairs: 0, supplemental_pairs: 1, receivable_payments: 0, payable_payments: 0, vendor_credits: 1,
            samples: [{
              id: 8, reciprocal_id: 7, kind: 'vendor_credit', document_group_id: 100, document_split_id: 101,
              related_group_id: 200, related_split_id: 201, cents: -129, date: '2024-01-02',
            }],
          },
        },
      },
    })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')
    const section = wrapper.getComponent({ name: 'BackupJournalPreview' })
    expect(section.text()).toContain('Decoded groups · 1, decoded splits · 2')
    expect(section.text()).toContain('Split records excluded after chain or layout validation · 1')
    expect(section.text()).toContain('Other recognized links with no effect on open balances · 1')
    const tables = section.findAll('table')
    expect(tables[0].findAll('tbody th').map((cell) => cell.text())).toEqual(['101', '99'])
    expect(tables[0].text()).toContain('+1.29')
    expect(tables[1].text()).toContain('Vendor credit')
    expect(tables[1].text()).toContain('-1.29')
    expect(section.find('button').exists()).toBe(false)
    if (current_step === 6) expect(wrapper.find('#upload-file').exists()).toBe(true)
    expect(fake.api.uploadGeneralLedger).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows read-only inventory totals and supported document identity', async () => {
    const fake = makeFakeApi({ run: { current_step: 9 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v6', compressed_bytes: 500,
        coverage: [{ class: 'inventory', status: 'preview', candidate_records: 9 }],
        journal: {
          splits: {
            candidate_records: 2, opaque_records: 0, invalid_records: 0,
            decoded_groups: 1, decoded_splits: 2, posting_groups: 1, nonposting_groups: 0, unresolved_groups: 0,
            groups: [{
              id: 100, date: '2024-05-06', classification: 'posting_candidate', split_count: 2,
              journal_number: '91002', document_type: 'Invoice', settlement: 'settled',
              splits: [{ id: 101, account_id: 49, cents: 100 }],
            }],
          },
          applications: {
            candidate_records: 0, opaque_records: 0, invalid_records: 0, reciprocal_pairs: 0,
            unclassified_pairs: 0, receivable_payments: 0, payable_payments: 0, vendor_credits: 0,
          },
          documents: { decoded_headers: 3, matched: 1, rejected: 2, unknown_kinds: 4 },
        },
        inventory: {
          inventory_items: 9, decoded_items: 9, mapped_items: 8, movement_count: 100, movement_groups: 53,
          supplemental_cost_entries: 65, direct_asset_cents: '100', supplemental_asset_cents: '0',
          supplemental_cogs_cents: '0', asset_change_cents: '100', closing_quantity: 1, closing_asset_cents: '693708',
          fractional_closing_quantities: 1, fractional_movement_quantities: 0, unsupported_closing_quantities: 1,
          unsupported_movement_quantities: 0, unattributed_asset_splits: 2, unclassified_companions: 0,
          unknown_item_companions: 0, conflicting_items: 0, conflicting_companions: 0,
          journal_incomplete: false, balances_verified: false,
          items: [{
            id: 90, name: 'Widget', income_account_id: 45, asset_account_id: 49, cogs_account_id: 52,
            closing_quantity: 1, closing_asset_cents: '693708', balance_status: 'unsupported_closing_quantity',
          }],
          movements: [{
            group_id: 100, split_id: 101, item_id: 90, journal_account_id: 49, asset_account_id: 49,
            cogs_account_id: 52, quantity: 1, direct_asset_cents: '100', supplemental_asset_cents: '0',
            supplemental_cogs_cents: '0',
          }],
        },
      },
    })
    const { wrapper } = await mountView(fake.api)
    const inventory = wrapper.getComponent({ name: 'BackupInventoryPreview' })
    expect(inventory.text()).toContain('9 inventory items · 100 movements · 65 supplemental cost entries')
    expect(inventory.text()).toContain('Closing inventory assets · 6,937.08')
    expect(inventory.text()).toContain('Closing quantities with a fractional or unsupported scale · 1')
    expect(inventory.text()).toContain('Inventory-asset splits without a recognized item movement · 2')
    expect(inventory.text()).toContain('Income 45')
    expect(inventory.text()).toContain('Asset 49')
    expect(inventory.text()).toContain('Cost 52')
    expect(inventory.text()).toContain('Journal account 49')
    expect(inventory.text()).toContain('Closing quantity is unsupported')
    expect(inventory.find('button').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Journal number 91002')
    wrapper.unmount()

    const setup = makeFakeApi({ run: { current_step: 1 } })
    vi.mocked(setup.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v6', compressed_bytes: 500,
        journal: {
          splits: {
            candidate_records: 2, opaque_records: 0, invalid_records: 0,
            decoded_groups: 1, decoded_splits: 2, posting_groups: 1, nonposting_groups: 0, unresolved_groups: 0,
            groups: [{
              id: 100, date: '2024-05-06', classification: 'posting_candidate', split_count: 1,
              journal_number: '91002', document_type: 'Invoice', settlement: 'settled',
              splits: [{ id: 101, cents: 100 }],
            }],
          },
          applications: {
            candidate_records: 0, opaque_records: 0, invalid_records: 0, reciprocal_pairs: 0,
            unclassified_pairs: 0, receivable_payments: 0, payable_payments: 0, vendor_credits: 0,
          },
          documents: { decoded_headers: 3, matched: 1, rejected: 2, unknown_kinds: 4 },
        },
      },
    })
    const setupView = await mountView(setup.api)
    const journal = setupView.wrapper.getComponent({ name: 'BackupJournalPreview' })
    expect(journal.text()).toContain('Journal numbers matched · 1, rejected headers · 2, unresolved document kinds · 4')
    expect(journal.text()).toContain('Journal number 91002')
    expect(journal.text()).toContain('Invoice')
    expect(journal.text()).toContain('Settled on the snapshot')
    expect(journal.find('button').exists()).toBe(false)
    setupView.wrapper.unmount()
  })

  it('creates the open items from the backup in opening balances and points full history at the ledger import', async () => {
    const side = {
      ambiguous_account_groups: 0, ambiguous_party_groups: 0, inconsistent_balance_groups: 0, groups_with_unresolved_links: 0,
      document_count: 2, open_cents: '57500', credit_count: 1, unapplied_cents: '-12000',
    }
    const result = {
      format: 'legacy_binary_qbb' as const, diagnostic: 'legacy_header_validated' as const, source_sha256: 'synthetic',
      decoder: 'legacy-qbb-v7', compressed_bytes: 500, history: { transactions: 5, lines: 10, unreadable: 0, receivables_cents: 45500, payables_cents: 10525 },
      open_balances: {
        provisional: true, rejected_chains: 0, unresolved_chains: 0, nonposting_chains: 0, opaque_split_records: 0,
        rejected_link_records: 0, opaque_link_records: 0, unclassified_pairs: 0, receivables: side, payables: { ...side, open_cents: '10525', unapplied_cents: '0' },
      },
    }

    const opening = makeFakeApi({ run: { mode: 'opening_balance', current_step: 7, fencing_token: 4 } })
    vi.mocked(opening.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'completed'), result })
    const openingView = await mountView(opening.api)
    expect(openingView.wrapper.getComponent({ name: 'BackupOpenItemsImport' }).props()).toMatchObject({
      jobId: 'backup-1', fence: 4, sourceHash: 'synthetic', side: 'receivables',
    })
    expect(openingView.wrapper.findComponent({ name: 'BackupOpenBalances' }).exists()).toBe(false)
    expect(openingView.wrapper.get('#upload-file').element.closest('[style*="display: none"]')).not.toBeNull()
    openingView.wrapper.unmount()

    const pending = makeFakeApi({ run: { mode: 'full_history', current_step: 7, fencing_token: 4 } })
    vi.mocked(pending.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'completed'), result })
    const pendingView = await mountView(pending.api)
    expect(pendingView.wrapper.findComponent({ name: 'BackupOpenItemsImport' }).exists()).toBe(false)
    expect(pendingView.wrapper.get('[data-testid="qbb-open-history"]').text()).toContain('Import the transactions on the General ledger step first.')
    pendingView.wrapper.unmount()

    const imported = makeFakeApi({ run: {
      mode: 'full_history', current_step: 8, fencing_token: 4,
      step_results: { general_ledger: { committed_at: '2026-12-05T10:00:00Z', summary: { ar_balance_cents: 45500, ap_balance_cents: 9000 } } },
    } })
    vi.mocked(imported.api.getBackupInspection).mockResolvedValue({ ...job('backup-1', 'completed'), result })
    const importedView = await mountView(imported.api)
    const note = importedView.wrapper.get('[data-testid="qbb-open-history"]').text()
    expect(note).toContain('Open bills come from the General ledger step')
    expect(note).toContain('Accounts Payable after the import')
    expect(note).toContain('These differ by 15.25.')
    importedView.wrapper.unmount()
  })

  it.each([
    [1, 'both'], [7, 'receivables'], [8, 'payables'],
  ])('shows the saved backup balance preview on wizard step %i', async (current_step, side) => {
    const fake = makeFakeApi({ run: { current_step } })
    const diagnostics = {
      ambiguous_account_groups: 0, ambiguous_party_groups: 0,
      inconsistent_balance_groups: 0, groups_with_unresolved_links: 1,
    }
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated',
        source_sha256: 'synthetic', decoder: 'legacy-qbb-v6', compressed_bytes: 500,
        coverage: [{ class: 'receivables_payables', status: 'preview' }],
        open_balances: {
          provisional: true, rejected_chains: 1, unresolved_chains: 0, nonposting_chains: 1,
          opaque_split_records: 0, rejected_link_records: 0, opaque_link_records: 1, unclassified_pairs: 1,
          receivables: {
            ...diagnostics, document_count: 2, open_cents: '9007199254740993',
            credit_count: 1, unapplied_cents: '-101',
            documents: [{
              group_id: 100, control_split_id: 101, account_id: 37, account_number: '1200', account_name: 'Receivables:Trade',
              party_id: 12, party_name: 'Example Customer',
              date: '2024-01-01', due_date: '2024-02-01', reference: 'INV-25',
              original_cents: '4000', balance_cents: '2017', has_unresolved_links: true,
            }],
          },
          payables: {
            ...diagnostics, document_count: 1, open_cents: '9873',
            credit_count: 0, unapplied_cents: '0',
          },
        },
      },
    })
    const { wrapper } = await mountView(fake.api)
    const preview = wrapper.getComponent({ name: 'BackupOpenBalances' })
    expect(preview.text()).toContain('provisional balances at the backup snapshot')
    expect(preview.text()).toContain('Unclassified reciprocal link pairs · 1')
    if (side !== 'payables') {
      expect(preview.text()).toContain('Open receivables')
      expect(preview.text()).toContain('2 open documents · 90,071,992,547,409.93')
      expect(preview.text()).toContain('1 unapplied credit or payment · -1.01')
      expect(preview.text()).toContain('Showing 1 of 2 rows in source group order.')
      expect(preview.text()).toContain('2024-02-01')
      expect(preview.text()).toContain('Example Customer')
      expect(preview.text()).toContain('1200 Receivables:Trade')
      expect(preview.text()).toContain('ID 12')
      expect(preview.text()).toContain('20.17')
      expect(preview.text()).toContain('Original 40.00')
      expect(preview.text()).not.toContain('100 / 101')
      expect(preview.text()).toContain('Unresolved link')
    } else {
      expect(preview.text()).not.toContain('Open receivables')
    }
    if (side !== 'receivables') {
      expect(preview.text()).toContain('Open payables')
      expect(preview.text()).toContain('1 open document · 98.73')
    } else {
      expect(preview.text()).not.toContain('Open payables')
    }
    expect(preview.find('button').exists()).toBe(false)
    if (current_step !== 1) expect(wrapper.find('#upload-file').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows the backup trial balance projection without replacing the CSV upload', async () => {
    const trial = {
      account_count: 71,
      debit_cents: '35263719',
      credit_cents: '35263719',
      included_groups: 860,
      included_splits: 3700,
      excluded_nonposting_groups: 11,
      zero_only_groups: 4,
      ambiguous_groups: 0,
      unresolved_accounts: 0,
      unresolved_amounts: 0,
      unresolved_supplemental: 0,
      supplemental_pairs: 65,
      supplemental_asset_cents: '-370',
      supplemental_cogs_cents: '370',
      candidate_records: 3856,
      opaque_records: 0,
      invalid_records: 0,
      decoded_groups: 871,
      earliest_date: '2023-12-01',
      latest_date: '2026-11-25',
      incomplete: false,
      balanced: true,
      projection_complete: true,
      rows: [{
        account_id: 49, number: '1300', name: 'Inventory Asset', full_name: 'Inventory Asset',
        native_type: 'OCASSET', debit_cents: '693708', credit_cents: '0',
      }],
    }
    const fake = makeFakeApi({ run: { current_step: 11 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v6', compressed_bytes: 500,
        coverage: [{ class: 'trial_balance', status: 'preview', candidate_records: 71 }],
        trial_balance: trial,
      },
    })
    const { wrapper } = await mountView(fake.api)
    const preview = wrapper.getComponent({ name: 'BackupTrialBalance' })
    expect(preview.text()).toContain('71 accounts with a balance · debits 352,637.19 · credits 352,637.19')
    expect(preview.text()).toContain('Groups left out because they do not post · 11')
    expect(preview.text()).toContain(en.quickbooksNativeType_OCASSET)
    expect(preview.text()).toContain('Zero-only groups · 4')
    expect(preview.text()).toContain('2023-12-01')
    expect(preview.text()).toContain('2026-11-25')
    expect(preview.text()).toContain('Inventory Asset')
    expect(preview.text()).toContain('6,937.08')
    expect(preview.find('button').exists()).toBe(false)
    expect(wrapper.find('#upload-file').exists()).toBe(true)
    expect(fake.api.uploadTrialBalance).not.toHaveBeenCalled()
    wrapper.unmount()

    const setup = makeFakeApi({ run: { current_step: 1 } })
    vi.mocked(setup.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v6', compressed_bytes: 500,
        coverage: [{ class: 'trial_balance', status: 'preview', candidate_records: 71 }],
        trial_balance: {
          ...trial,
          opaque_records: 810,
          unresolved_amounts: 549,
          incomplete: true,
          projection_complete: false,
        },
      },
    })
    const setupView = await mountView(setup.api)
    const setupTrial = setupView.wrapper.getComponent({ name: 'BackupTrialBalance' })
    expect(setupTrial.text()).toContain('71 accounts with a balance')
    expect(setupTrial.text()).toContain('Included postings balance.')
    expect(setupTrial.text()).toContain('This projection is incomplete.')
    expect(setupTrial.text()).toContain('Transaction records with an unrecognized layout · 810')
    expect(setupTrial.text()).toContain('Unresolved amounts · 549')
    expect(setupView.wrapper.text()).toContain('71 accounts in the projection')
    expect(setupView.wrapper.text()).toContain('Read-only preview')
    setupView.wrapper.unmount()
  })

  it('requires a payment classification, preview, and confirmation to restore supported settings', async () => {
    const fake = makeFakeApi({ run: { fencing_token: 4 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v4', compressed_bytes: 500,
        unattributed_families: [{ group: 3, records: 8 }],
        lists: {
          terms: [
            { id: 1, name: '2% 10 Net 30', due_days: 30, discount_percent: 2, discount_days: 10 },
            { id: 2, name: 'Net 30', due_days: 30 },
          ],
          payment_methods: [{ id: 2, name: 'Check' }],
        },
      },
    })
    vi.mocked(fake.api.previewBackupConfiguration).mockResolvedValue({
      destination: 'Acme', approval: 'proof', created: 0, matched: 0,
      rows: [
        { id: 2, kind: 'term', name: 'Net 30', due_days: 30, action: 'create' },
        { id: 2, kind: 'method', name: 'Check', due_days: 0, classification: 'cheque', action: 'match' },
      ],
    })
    vi.mocked(fake.api.commitBackupConfiguration).mockResolvedValue({ destination: 'Acme', created: 1, matched: 1 })
    const { wrapper } = await mountView(fake.api)
    const section = wrapper.getComponent({ name: 'BackupPaymentRestore' })
    const button = (label: string) => section.findAll('button').find((node) => node.text() === label)!

    expect(wrapper.text()).toContain(en.quickbooksBackupNamesUnavailable)
    expect(wrapper.text()).toContain('Backup record group 3')
    expect(section.get('tbody tr').findAll('td').map((cell) => cell.text())).toEqual([
      '2% 10 Net 30', '30', '2% within 10 days',
    ])
    const terms = section.findAll('input[type="checkbox"]')
    expect(terms[0]!.attributes('disabled')).toBeDefined()
    expect((section.get('select').element as HTMLSelectElement).value).toBe('')
    expect(button(en.quickbooksBackupPaymentPreview).attributes('disabled')).toBeDefined()
    await terms[1]!.setValue(true)
    await section.get('select').setValue('cheque')
    await button(en.quickbooksBackupPaymentPreview).trigger('click')
    await flushPromises()
    const selection = { fencing_token: 4, source_sha256: 'synthetic', term_ids: [2], methods: { 2: 'cheque' } }
    expect(fake.api.previewBackupConfiguration).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', selection)
    expect(section.text()).toContain(en.quickbooksBackupPaymentAction_match)
    expect(button(en.quickbooksBackupPaymentApply).attributes('disabled')).toBeDefined()
    await section.findAll('input[type="checkbox"]')[2]!.setValue(true)
    await section.get('select').setValue('card')
    expect(button(en.quickbooksBackupPaymentApply)).toBeUndefined()
    await section.get('select').setValue('cheque')
    await button(en.quickbooksBackupPaymentPreview).trigger('click')
    await flushPromises()
    await section.findAll('input[type="checkbox"]')[2]!.setValue(true)
    await button(en.quickbooksBackupPaymentApply).trigger('click')
    await flushPromises()
    expect(fake.api.commitBackupConfiguration).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', {
      ...selection, approval: 'proof', destination: 'Acme',
    })
    expect(section.get('[role="status"]').text()).toContain('1 created, 1 matched')
    wrapper.unmount()
  })

  it('shows unresolved mapping on the customers step for an inspected backup', async () => {
    const fake = makeFakeApi({ run: { current_step: 4, step_key: 'customers' } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v4', compressed_bytes: 500,
        coverage: [{ class: 'customers_jobs', status: 'unresolved' }],
      },
    })
    const { wrapper } = await mountView(fake.api)
    expect(wrapper.text()).toContain(en.quickbooksBackupNamesUnavailable)
    expect(wrapper.findComponent({ name: 'BackupPaymentRestore' }).exists()).toBe(false)
    wrapper.unmount()
  })

  it('resumes a staged QBB chart and submits only a previewed, explicitly approved selection', async () => {
    const fake = makeFakeApi({ run: { current_step: 2, fencing_token: 4 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v3', compressed_bytes: 500, chart_restorable: true,
      },
    })
    const additionalRows = Array.from({ length: 100 }, (_, i) => ({
      id: 100 + i, name: `Account ${i + 1}`, path: `Account ${i + 1}`, type_code: 12, native_type: 'EXP',
    }))
    vi.mocked(fake.api.reviewBackupChart).mockResolvedValue({
      destination: 'Acme',
      rows: [
        { id: 10, name: 'Expenses', path: 'Expenses', number: '05001', type_code: 12, native_type: 'EXP' },
        { id: 4279304212, parent_id: 10, name: 'Supplies', path: 'Expenses:Supplies', type_code: 12, native_type: 'EXP' },
        { id: 30, name: 'Heading', path: 'Heading', type_code: 15, native_type: 'NONPOSTING', exclusion: 'nonposting' },
        ...additionalRows,
      ],
    })
    vi.mocked(fake.api.previewBackupChart).mockResolvedValue({
      destination: 'Acme', approval: 'server-approval',
      result: {
        is_dry_run: true, errors: [], created_ids: [],
        preview_rows: [
          { row: 1, code: '05001-2', name: 'Expenses', parent: null, action: 'create', source_code: '05001' },
          { row: 2, code: 'Supplies', name: 'Supplies', parent: 'Expenses', action: 'create' },
        ],
        summary: { rows: 2, created: 0, skipped_existing: 0, would_create: 2, errors: 0 },
        starter: [
          { code: '1100', name: 'Accounts Receivable', action: 'adopted', new_code: '1200', new_name: 'Accounts Receivable' },
          { code: '1000', name: 'Checking', action: 'removed' },
          { code: '2300', name: 'Employee Reimbursements Payable', action: 'kept', reason: 'required', new_code: '2301' },
        ],
      },
    })
    vi.mocked(fake.api.commitBackupChart).mockResolvedValue({
      rows: 2, created: 2, skipped_existing: 0, would_create: 2, errors: 0,
    })

    const { wrapper } = await mountView(fake.api)
    expect(fake.api.reviewBackupChart).toHaveBeenCalledWith('acme', 'run-1', 'backup-1')
    expect(wrapper.text()).toContain(en.quickbooksBackupChartActiveReview)
    expect(wrapper.text()).toContain('Expenses:Supplies')
    expect(wrapper.text()).toContain(en.quickbooksBackupExclusion_nonposting)
    const preview = wrapper.get('[data-testid="qbb-chart-preview"]')
    expect(preview.attributes('disabled')).toBeDefined()
    const rows = wrapper.get('table[aria-labelledby="quickbooks-restore-chart-heading"]').findAll('tbody tr')
    expect(rows).toHaveLength(100)
    expect(rows[2].find('input').exists()).toBe(false)
    await rows[0].get('input').setValue(true)
    expect(wrapper.text()).toContain('Selected 1 of 102 accounts')
    expect(wrapper.get('[data-testid="qbb-chart-unselected"]').text()).toContain('Accounts not selected: 101.')
    await wrapper.get('[data-testid="qbb-chart-select-all"]').trigger('click')
    expect(wrapper.text()).toContain('Selected 102 of 102 accounts')
    expect(wrapper.find('[data-testid="qbb-chart-unselected"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="qbb-chart-select-all"]').exists()).toBe(false)
    await preview.trigger('click')
    await flushPromises()

    const selection = { fencing_token: 4, source_sha256: 'synthetic', selected_ids: [10, 4279304212, ...additionalRows.map((row) => row.id)] }
    expect(fake.api.previewBackupChart).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', selection)
    const commit = wrapper.get('[data-testid="qbb-chart-commit"]')
    expect(commit.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('Create active · 05001-2')
    expect(wrapper.text()).toContain('Number 05001 is used by another account here, so this one gets a new number.')
    const starter = wrapper.get('[data-testid="qbb-chart-starter"]').findAll('li').map((row) => row.text())
    expect(starter).toEqual([
      '1100 Accounts Receivable — becomes 1200 Accounts Receivable from the backup',
      '1000 Checking — removed (not used)',
      '2300 Employee Reimbursements Payable — kept, required by Juniper Tally; moved to 2301 so the backup keeps its number',
    ])
    expect(fake.api.commitBackupChart).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="qbb-chart-confirm"]').setValue(true)
    await commit.trigger('click')
    await flushPromises()

    expect(fake.api.commitBackupChart).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', {
      ...selection, approval: 'server-approval', destination: 'Acme',
    })
    expect(wrapper.text()).toContain('Accounts created from the backup · 2')
    expect(fake.api.inspectBackup).not.toHaveBeenCalled()
    expect(fake.api.uploadChart).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain(en.quickbooksBackupExportInstead)
    expect(wrapper.get('#upload-file').element.closest('[style*="display: none"]')).not.toBeNull()
    expect(wrapper.get('[data-testid="skip-step"]').isVisible()).toBe(true)
    const numberCell = wrapper.get('table[aria-labelledby="quickbooks-restore-chart-heading"]').findAll('tbody tr')[0].findAll('td')[1]
    expect(numberCell.classes()).toContain('whitespace-nowrap')
    expect(numberCell.classes()).not.toContain('wrap-anywhere')
    wrapper.unmount()
  })

  it('shows the reconciliation accounts QuickBooks remembered for a bank account', async () => {
    const fake = makeFakeApi({ run: { current_step: 2, fencing_token: 4 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v3', compressed_bytes: 500, chart_restorable: true,
      },
    })
    vi.mocked(fake.api.reviewBackupChart).mockResolvedValue({
      destination: 'Acme',
      selected_ids: [34, 8],
      rows: [
        { id: 34, name: 'Operating', path: 'Operating', number: '101', type_code: 0, native_type: 'BANK', service_charge_id: 8, interest_id: 79 },
        { id: 8, name: 'Bank Service Charges', path: 'Bank Service Charges', number: '605', type_code: 12, native_type: 'EXP' },
        { id: 79, name: 'Interest Earned', path: 'Interest Earned', number: '400', type_code: 13, native_type: 'EXINC' },
      ],
    })
    const { wrapper } = await mountView(fake.api)
    const bank = wrapper.get('table[aria-labelledby="quickbooks-restore-chart-heading"]').findAll('tbody tr')[0]
    expect(bank.text()).toContain('Reconciliation service charges: Bank Service Charges')
    expect(bank.text()).not.toContain('Bank Service Charges (not selected)')
    expect(bank.text()).toContain('Reconciliation interest: Interest Earned (not selected)')
    await wrapper.get('table[aria-labelledby="quickbooks-restore-chart-heading"]').findAll('tbody tr')[2].get('input').setValue(true)
    expect(bank.text()).not.toContain('(not selected)')
    wrapper.unmount()
  })

  it('explains chart restore errors and keeps the export upload secondary', async () => {
    const fake = makeFakeApi({ run: { current_step: 2, fencing_token: 4 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v3', compressed_bytes: 500, chart_restorable: true,
      },
    })
    vi.mocked(fake.api.reviewBackupChart).mockResolvedValue({
      destination: 'Acme',
      rows: [
        { id: 10, name: 'Checking', path: 'Checking', number: '1000', type_code: 0, native_type: 'BANK' },
        { id: 11, name: 'Duplicate', path: 'Duplicate', type_code: 12, native_type: 'EXP' },
      ],
    })
    vi.mocked(fake.api.previewBackupChart).mockResolvedValue({
      destination: 'Acme',
      result: {
        is_dry_run: true, created_ids: [],
        errors: [{ row: 2, message: 'Account number conflicts with an existing account.' }],
        preview_rows: [
          { row: 1, code: '1000', name: 'Checking', parent: null, action: 'create' },
          { row: 2, code: 'Duplicate', name: 'Duplicate', parent: null, action: 'create' },
        ],
        summary: { rows: 2, created: 0, skipped_existing: 0, would_create: 1, errors: 1 },
      },
    })
    const { wrapper } = await mountView(fake.api)
    const table = wrapper.get('table[aria-labelledby="quickbooks-restore-chart-heading"]')
    await table.findAll('tbody tr')[0].get('input').setValue(true)
    await table.findAll('tbody tr')[1].get('input').setValue(true)
    await wrapper.get('[data-testid="qbb-chart-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain(en.quickbooksBackupChartErrorsBlock)
    expect(wrapper.text()).toContain('Account number conflicts with an existing account.')
    expect(wrapper.text()).toContain(en.quickbooksNativeType_BANK)
    expect(wrapper.find('[data-chart-error="true"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="qbb-chart-commit"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="qbb-chart-confirm"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('labels directory coverage as restorable and tells items to use an export', async () => {
    const fake = makeFakeApi()
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v4', compressed_bytes: 500,
        coverage: [
          { class: 'customers_jobs', status: 'preview' },
          { class: 'vendors', status: 'preview' },
          { class: 'trial_balance', status: 'preview', candidate_records: 2 },
        ],
      },
    })
    const { wrapper } = await mountView(fake.api)
    const lines = wrapper.findAll('dl div').map((row) => row.text())
    expect(lines.find((line) => line.includes(en.quickbooksBackupClass_customers_jobs))).toContain(en.quickbooksBackupCoverage_directory)
    expect(lines.find((line) => line.includes(en.quickbooksBackupClass_vendors))).toContain(en.quickbooksBackupCoverage_directory)
    expect(lines.find((line) => line.includes(en.quickbooksBackupClass_trial_balance))).toContain(en.quickbooksBackupCoverage_preview)
    wrapper.unmount()

    const items = makeFakeApi({ run: { current_step: 6 } })
    vi.mocked(items.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v4', compressed_bytes: 500,
        coverage: [{ class: 'items', status: 'unresolved' }],
      },
    })
    const itemsView = await mountView(items.api)
    expect(itemsView.wrapper.get('h2').text()).toBe(en.quickbooksStepItems)
    expect(itemsView.wrapper.text()).toContain(en.quickbooksBackupExportOnly)
    expect(itemsView.wrapper.text()).not.toContain('Backup coverage for this step')
    expect(itemsView.wrapper.get('#upload-file').isVisible()).toBe(true)
    itemsView.wrapper.unmount()
  })

  it('honours the full_history query parameter on first load', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    expect(fake.api.startOrResumeRun).toHaveBeenCalledWith('acme', { mode: 'full_history' })
    expect(navButtons(wrapper)).toHaveLength(9)
  })

  it('switches modes while fresh and disables the selector after a commit', async () => {
    const fresh = makeFakeApi()
    const { wrapper } = await mountView(fresh.api)

    await wrapper.get('input[value="full_history"]').setValue()
    await flushPromises()

    expect(fresh.api.updateSetup).toHaveBeenCalledWith('acme', { mode: 'full_history' })
    expect(navButtons(wrapper)).toHaveLength(9)
    expect(wrapper.find('#history-start-date').exists()).toBe(true)

    const lockedApi = makeFakeApi({
      run: {
        current_step: 1,
        is_fresh: false,
        step_results: { customers: { committed_at: '2026-01-01T00:00:00Z' } },
      },
    }).api
    const locked = await mountView(lockedApi)

    const radio = locked.wrapper.get('input[value="full_history"]').element as HTMLInputElement
    expect(radio.disabled).toBe(true)
    expect(locked.wrapper.text()).toContain('the import mode can no longer change')
  })

  it('shows opening balance defaults and saves them before continuing', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake.api)

    expect((wrapper.get('#conversion-date').element as HTMLInputElement).value).toBe('2025-12-31')
    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    expect((checkboxes[0].element as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[1].element as HTMLInputElement).checked).toBe(true)

    await wrapper.get('#conversion-date').setValue('2025-06-30')
    await checkboxes[1].setValue(false)
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.updateSetup).toHaveBeenCalledWith('acme', {
      mode: 'opening_balance',
      conversion_date: '2025-06-30',
      open_invoices_use_original_date: true,
      open_bills_use_original_date: false,
    })
    expect(fake.api.jumpToStep).toHaveBeenCalledWith('acme', 2)
    expect(wrapper.get('h2').text()).toBe('Chart of accounts')
  })

  it('shows full history defaults from the run and saves the full option set', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('input[value="full_history"]').setValue()
    await flushPromises()

    expect((wrapper.get('#history-start-date').element as HTMLInputElement).value).toBe('2025-12-31')
    expect((wrapper.get('#source-format').element as HTMLSelectElement).value).toBe('csv')
    const checkboxes = wrapper.findAll('input[type="checkbox"]')
    expect((checkboxes[0].element as HTMLInputElement).checked).toBe(false)
    expect((checkboxes[1].element as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[2].element as HTMLInputElement).checked).toBe(false)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.updateSetup).toHaveBeenLastCalledWith('acme', {
      mode: 'full_history',
      history_start_date: '2025-12-31',
      source_format: 'csv',
      auto_create_accounts: false,
      link_contact_names: true,
      reconstruct_documents: false,
    })
    expect(fake.api.jumpToStep).toHaveBeenCalledWith('acme', 2)
  })

  it('skips optional steps and returns to an earlier committed step without losing results', async () => {
    const fake = makeFakeApi({
      run: {
        current_step: 6,
        step_results: { customers: { committed_at: '2026-01-01T00:00:00Z' } },
      },
    })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.get('h2').text()).toBe('Items')
    await wrapper.get('[data-testid="skip-step"]').trigger('click')
    await flushPromises()

    expect(fake.api.skipStep).toHaveBeenCalledWith('acme', 'items')
    expect(wrapper.get('h2').text()).toBe('Open invoices')
    const itemsNav = navButtons(wrapper)[5]
    expect(itemsNav.text()).toContain('Skipped')

    await navButtons(wrapper)[1].trigger('click')
    await flushPromises()

    expect(fake.api.jumpToStep).toHaveBeenCalledWith('acme', 2)
    expect(wrapper.get('h2').text()).toBe('Chart of accounts')
    const customersNav = navButtons(wrapper)[3]
    expect(customersNav.text()).toContain('Done')
    expect(fake.getRun().step_results.customers?.committed_at).toBe('2026-01-01T00:00:00Z')
  })

  it('can skip the optional chart import and keep the seeded accounts', async () => {
    const fake = makeFakeApi({ run: { current_step: 2 } })
    const { wrapper } = await mountView(fake.api)
    await wrapper.get('[data-testid="skip-step"]').trigger('click')
    await flushPromises()
    expect(fake.api.skipStep).toHaveBeenCalledWith('acme', 'chart_of_accounts')
    expect(wrapper.get('h2').text()).toBe('Confirm control accounts')
  })

  it('previews and commits the chart, showing summary rows and diagnostics', async () => {
    const fake = makeFakeApi({ run: { current_step: 2 } })
    const { wrapper } = await mountView(fake.api)

    const file = new File(['code,name'], 'chart.csv', { type: 'text/csv' })
    await selectFiles(wrapper.get<HTMLInputElement>('#upload-file'), [file])
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.uploadChart).toHaveBeenCalledWith('acme', 'preview', file)
    const panel = wrapper.get('[data-testid="preview-panel"]')
    expect(panel.text()).toContain('Would create')
    expect(panel.text()).toContain('Row 3:')
    expect(panel.text()).toContain('Unknown subtype "mystery".')
    expect(wrapper.get('[data-testid="preview-table"]').text()).toContain('Cash')
    expect(wrapper.get('[data-testid="preview-table"]').text()).toContain('1000')

    await wrapper.get('[data-testid="commit"]').trigger('click')
    await flushPromises()

    expect(fake.api.uploadChart).toHaveBeenLastCalledWith('acme', 'commit', file)
    expect(navButtons(wrapper)[1].text()).toContain('Done')
  })

  it('shows upload errors inline', async () => {
    const fake = makeFakeApi({ run: { current_step: 2 } })
    const { wrapper } = await mountView(fake.api)
    vi.mocked(fake.api.uploadChart).mockRejectedValueOnce(
      new QuickBooksApiError(400, 'The chart import contains invalid values.'),
    )

    await selectFiles(wrapper.get<HTMLInputElement>('#upload-file'), [new File(['x'], 'chart.csv')])
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('The chart import contains invalid values.')
    expect(wrapper.find('[data-testid="preview-panel"]').exists()).toBe(false)
  })

  it('loads the nine control accounts and saves a remapped role', async () => {
    const fake = makeFakeApi({ run: { current_step: 3 } })
    const { wrapper } = await mountView(fake.api)

    expect(fake.api.getControlAccounts).toHaveBeenCalledWith('acme')
    expect(wrapper.findAll('select[data-role]')).toHaveLength(9)
    expect(
      (wrapper.get('select[data-role="accounts_receivable"]').element as HTMLSelectElement).value,
    ).toBe('1')

    await wrapper.get('select[data-role="accounts_receivable"]').setValue('2')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.saveControlAccounts).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({ accounts_receivable: 2, accounts_payable: 1 }),
    )
    expect(fake.api.jumpToStep).toHaveBeenCalledWith('acme', 4)
    expect(wrapper.text()).toContain('Control accounts saved.')
  })

  it('labels the first-file preview and sends every general ledger file', async () => {
    const fake = makeFakeApi({ run: { mode: 'full_history', current_step: 6 } })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    const first = new File(['a'], 'jan.csv', { type: 'text/csv' })
    const second = new File(['b'], 'feb.csv', { type: 'text/csv' })
    await selectFiles(wrapper.get<HTMLInputElement>('#upload-file'), [first, second])

    expect(wrapper.get('[data-testid="first-file-note"]').text()).toContain(
      'Preview inspects the first selected file. Commit includes all 2 files.',
    )

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.uploadGeneralLedger).toHaveBeenCalledTimes(1)
    const call = vi.mocked(fake.api.uploadGeneralLedger).mock.calls[0]
    expect(call[0]).toBe('acme')
    expect(call[1]).toBe('preview')
    expect(call[2].files.map((file) => file.name)).toEqual(['jan.csv', 'feb.csv'])
    expect(call[2].sourceFormat).toBe('csv')
    expect(call[2].linkContactNames).toBe(true)
    expect(call[2].autoCreateAccounts).toBe(false)
    expect(wrapper.get('[data-testid="preview-first-file-note"]').text()).toContain(
      'Preview shows the first selected file only.',
    )
    expect(wrapper.get('[data-testid="preview-panel"]').text()).toContain('Transactions')
  })

  it('starts, polls and cancels a general-ledger replay job', async () => {
    const completedResult = { ...REPLAY_PREVIEW, is_dry_run: false }
    const fake = makeFakeApi({
      run: { mode: 'full_history', current_step: 6 },
      replayJobs: [
        job('job-9', 'queued', 0, 10),
        job('job-9', 'running', 4, 10),
        { ...job('job-9', 'completed', 10, 10), result: completedResult },
      ],
    })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')
    await selectFiles(wrapper.get<HTMLInputElement>('#upload-file'), [
      new File(['a'], 'jan.csv', { type: 'text/csv' }),
    ])

    await wrapper.get('[data-testid="commit"]').trigger('click')
    await flushPromises()
    expect(fake.api.startGeneralLedgerReplay).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="replay-panel"]').text()).toContain('of 10')

    expect(fake.api.getReplayJob).toHaveBeenCalledWith('acme', 'job-9')
    expect(wrapper.get('[data-testid="replay-panel"]').text()).toContain('4 of 10')
    expect(wrapper.find('[data-testid="replay-cancel"]').exists()).toBe(true)

    await wrapper.get('[data-testid="replay-cancel"]').trigger('click')
    await flushPromises()
    expect(fake.api.cancelReplayJob).toHaveBeenCalledWith('acme', 'job-9')
    expect(wrapper.text()).toContain('Replay canceled')
  })

  it('imports the backup transactions from an approved preview and polls the replay', async () => {
    const completedResult = { ...REPLAY_PREVIEW, is_dry_run: false }
    const fake = makeFakeApi({
      run: { mode: 'full_history', current_step: 6, fencing_token: 4 },
      replayJobs: [job('job-7', 'running', 2, 5), { ...job('job-7', 'completed', 5, 5), result: completedResult }],
    })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v7', compressed_bytes: 500, history: { transactions: 5, lines: 10, unreadable: 0 },
      },
    })
    vi.mocked(fake.api.previewBackupHistory).mockResolvedValue({
      approval: 'server-approval', destination: 'Acme', types: [{ type: 'Check', transactions: 5 }],
      result: { ...REPLAY_PREVIEW, backup: { unresolved: [], unresolved_total: 0, nonposting: 0, unlinked_names: 0 } },
    })
    vi.mocked(fake.api.commitBackupHistory).mockResolvedValue(job('job-7', 'queued', 0, 5))
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    expect(wrapper.text()).toContain('5 transactions (10 lines) were read from this backup')
    // The Journal upload is the alternative, behind its own toggle.
    expect(wrapper.text()).toContain(en.quickbooksBackupExportInstead)
    expect(wrapper.get('#upload-file').element.closest('[style*="display: none"]')).not.toBeNull()

    await wrapper.get('[data-testid="qbb-history-preview"]').trigger('click')
    await flushPromises()
    expect(fake.api.previewBackupHistory).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', { fencing_token: 4, source_sha256: 'synthetic' })
    await wrapper.get('[data-testid="qbb-history-confirm"]').setValue(true)
    await wrapper.get('[data-testid="qbb-history-commit"]').trigger('click')
    await flushPromises()
    expect(fake.api.commitBackupHistory).toHaveBeenCalledWith('acme', 'run-1', 'backup-1', {
      fencing_token: 4, source_sha256: 'synthetic', approval: 'server-approval', destination: 'Acme',
    })
    await vi.waitFor(() => expect(fake.api.getReplayJob).toHaveBeenCalledWith('acme', 'job-7'))
    expect(fake.api.startGeneralLedgerReplay).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('resumes polling a replay after a page reload', async () => {
    const completedResult = { ...REPLAY_PREVIEW, is_dry_run: false }
    const fake = makeFakeApi({
      run: {
        mode: 'full_history',
        current_step: 6,
        step_results: { general_ledger: { status: 'running', job_id: 'job-7', progress: 3 } },
      },
      replayJobs: [{ ...job('job-7', 'completed', 10, 10), result: completedResult }],
    })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    await new Promise((resolve) => setTimeout(resolve, 10))
    await flushPromises()
    expect(fake.api.getReplayJob).toHaveBeenCalledWith('acme', 'job-7')
    expect(wrapper.text()).toContain('General ledger committed.')
    expect(wrapper.find('[data-testid="replay-panel"]').exists()).toBe(false)
  })

  it('finalizes full history open by default and locks only when asked', async () => {
    const openApi = makeFakeApi({ run: { mode: 'full_history', current_step: 9 } }).api
    const open = await mountView(openApi, '/acme/import-from-quickbooks?mode=full_history')

    expect((open.wrapper.get('[data-testid="lock-history"]').element as HTMLInputElement).checked).toBe(false)
    await open.wrapper.get('[data-testid="finalize"]').trigger('click')
    await flushPromises()
    expect(openApi.finalizeRun).toHaveBeenCalledWith('acme', false)
    expect(open.router.currentRoute.value.name).toBe('staff-home')
    expect(open.router.currentRoute.value.query.quickbooks).toBe('imported')

    const lockedApi = makeFakeApi({ run: { mode: 'full_history', current_step: 9 } }).api
    const locked = await mountView(lockedApi, '/acme/import-from-quickbooks?mode=full_history')
    await locked.wrapper.get('[data-testid="lock-history"]').setValue(true)
    await locked.wrapper.get('[data-testid="finalize"]').trigger('click')
    await flushPromises()
    expect(lockedApi.finalizeRun).toHaveBeenCalledWith('acme', true)
  })

  it('shows that finishing is still working until the server answers', async () => {
    const fake = makeFakeApi({ run: { mode: 'full_history', current_step: 9 } })
    let answer: () => void = () => {}
    const original = fake.api.finalizeRun
    vi.mocked(fake.api.finalizeRun).mockImplementationOnce(
      (slug: string, lock: boolean) =>
        new Promise<Awaited<ReturnType<typeof original>>>((resolve) => {
          answer = () => resolve(original(slug, lock) as never)
        }),
    )
    const { wrapper, router } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    await wrapper.get('[data-testid="finalize"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="finalizing"]').text()).toContain('Finishing the import')
    expect(wrapper.get('[data-testid="finalize"]').attributes('disabled')).toBeDefined()
    expect(router.currentRoute.value.name).toBe('quickbooks-import')

    answer()
    await flushPromises()
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('staff-home')
  })

  it('locks opening balances through the conversion date without asking', async () => {
    const fake = makeFakeApi({ run: { current_step: 12 } })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.text()).toContain('locks the books through 2025-12-31')
    await wrapper.get('[data-testid="finalize"]').trigger('click')
    await flushPromises()

    expect(fake.api.finalizeRun).toHaveBeenCalledWith('acme', true)
  })

  it('folds the export-only options for a backup and follows the backup on Review', async () => {
    const backup = (step: number, results = {}) => {
      const fake = makeFakeApi({ run: { mode: 'full_history', current_step: step, step_results: results } })
      vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
        ...job('backup-1', 'completed'),
        result: {
          format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
          decoder: 'legacy-qbb-v7', compressed_bytes: 500, history: { transactions: 5, lines: 10, unreadable: 0 },
        },
      })
      return fake
    }
    const setupView = await mountView(backup(1).api, '/acme/import-from-quickbooks?mode=full_history')
    expect(setupView.wrapper.text()).toContain(en.quickbooksHistoryStartDateBackupHint)
    const options = setupView.wrapper.get('[data-testid="history-export-options"]')
    expect(options.element.tagName).toBe('DETAILS')
    expect((options.element as HTMLDetailsElement).open).toBe(false)
    expect(options.text()).toContain(en.quickbooksHistoryExportOptions)
    expect(options.find('#source-format').exists()).toBe(true)

    const done = { committed_at: '2026-12-05T10:00:00Z' }
    const review = await mountView(backup(9, { setup: done, customers: done, vendors: done, general_ledger: done }).api,
      '/acme/import-from-quickbooks?mode=full_history')
    const rows = review.wrapper.findAll('li').map((row) => row.text())
    expect(rows).toContain('SetupDone')
    expect(rows).toContain('CustomersDone')
    expect(rows).toContain(`Open invoices${en.quickbooksReviewInLedger}`)
    expect(rows).toContain(`Open bills${en.quickbooksReviewInLedger}`)
    expect(review.wrapper.get('[data-testid="rollback"]').text()).toBe(en.quickbooksRollbackBackup)
  })

  it('saves the choice to use only the backup accounts', async () => {
    const fake = makeFakeApi({ run: { mode: 'full_history', current_step: 1 } })
    vi.mocked(fake.api.getBackupInspection).mockResolvedValue({
      ...job('backup-1', 'completed'),
      result: {
        format: 'legacy_binary_qbb', diagnostic: 'legacy_header_validated', source_sha256: 'synthetic',
        decoder: 'legacy-qbb-v7', compressed_bytes: 500, history: { transactions: 5, lines: 10, unreadable: 0 },
      },
    })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')
    const choice = wrapper.get('[data-testid="backup-chart-only"]')
    expect(choice.text()).toContain(en.quickbooksBackupChartOnlyHint)
    await choice.get('input[type="checkbox"]').setValue(true)
    await wrapper.get('[data-testid="save-setup"]').trigger('submit')
    await flushPromises()
    expect(fake.api.updateSetup).toHaveBeenCalledWith('acme', expect.objectContaining({ backup_chart_only: true }))
  })

  it('keeps the export options open without a backup', async () => {
    const { wrapper } = await mountView(makeFakeApi({ run: { mode: 'full_history', current_step: 1 } }).api,
      '/acme/import-from-quickbooks?mode=full_history')
    expect(wrapper.get('[data-testid="history-export-options"]').element.tagName).toBe('DIV')
    expect(wrapper.text()).not.toContain(en.quickbooksHistoryStartDateBackupHint)
    expect(wrapper.find('[data-testid="backup-chart-only"]').exists()).toBe(false)
  })

  it('rolls back full history journals after confirmation', async () => {
    const fake = makeFakeApi({ run: { mode: 'full_history', current_step: 9 } })
    const { wrapper } = await mountView(fake.api, '/acme/import-from-quickbooks?mode=full_history')

    await wrapper.get('[data-testid="rollback"]').trigger('click')
    expect(wrapper.find('[data-testid="rollback-confirm"]').exists()).toBe(true)
    await wrapper.get('[data-testid="rollback-confirm"]').trigger('click')
    await flushPromises()

    expect(fake.api.rollbackFullHistory).toHaveBeenCalledWith('acme')
    expect(wrapper.text()).toContain('Removed 4 journal entries.')
  })

  it('closes the abandon confirmation on native dialog cancellation', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake.api)
    const opener = wrapper.get('[data-testid="abandon"]')
    await opener.trigger('click')
    const dialog = wrapper.get<HTMLDialogElement>('dialog[aria-label="Abandon migration"]')
    expect(dialog.element.open).toBe(true)
    expect(dialog.text()).toContain('Already-imported data stays in the company.')
    await dialog.trigger('cancel')
    expect(dialog.element.open).toBe(false)
    expect(wrapper.find('[data-testid="abandon-confirm"]').exists()).toBe(false)
    expect(fake.api.abandonRun).not.toHaveBeenCalled()
  })

  it('keeps the import when abandoning is declined', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake.api)
    await wrapper.get('[data-testid="abandon"]').trigger('click')
    const dialog = wrapper.get<HTMLDialogElement>('dialog[aria-label="Abandon migration"]')
    await dialog.findAll('button').find((node) => node.text() === en.quickbooksAbandonNo)!.trigger('click')
    expect(dialog.element.open).toBe(false)
    expect(fake.api.abandonRun).not.toHaveBeenCalled()
  })

  it('abandons the import and returns to the dashboard', async () => {
    const fake = makeFakeApi()
    const { wrapper, router } = await mountView(fake.api)

    await wrapper.get('[data-testid="abandon"]').trigger('click')
    await wrapper.get('[data-testid="abandon-confirm"]').trigger('click')
    await flushPromises()

    expect(fake.api.abandonRun).toHaveBeenCalledWith('acme')
    expect(router.currentRoute.value.name).toBe('staff-home')
    expect(router.currentRoute.value.path).toBe('/acme/dashboard')
  })

  it('finishes later without abandoning the run', async () => {
    const fake = makeFakeApi()
    const { wrapper, router } = await mountView(fake.api)

    await wrapper.get('[data-testid="finish-later"]').trigger('click')
    await flushPromises()

    expect(fake.api.abandonRun).not.toHaveBeenCalled()
    expect(router.currentRoute.value.name).toBe('staff-home')
    expect(router.currentRoute.value.path).toBe('/acme/dashboard')
  })

  it('downloads the CSV template through the authenticated API client', async () => {
    const fake = makeFakeApi({ run: { current_step: 2 } })
    const { wrapper } = await mountView(fake.api)
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:template-csv')
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const originalCreateElement = document.createElement.bind(document)
    let createdAnchors: HTMLAnchorElement[] = []
    const createElement = vi.spyOn(document, 'createElement').mockImplementation(((tagName: string) => {
      const el = originalCreateElement(tagName)
      if (tagName.toLowerCase() === 'a') {
        createdAnchors.push(el as HTMLAnchorElement)
      }
      return el
    }) as typeof document.createElement)

    try {
      await wrapper.get('[data-testid="template-link"]').trigger('click')
      await flushPromises()

      expect(fake.api.downloadTemplate).toHaveBeenCalledWith('acme', 'chart_of_accounts')
      expect(createObjectURL).toHaveBeenCalledTimes(1)
      expect(click).toHaveBeenCalledTimes(1)
      expect(createdAnchors[0]?.download).toBe('qb-import-chart_of_accounts-template.csv')
      expect(createdAnchors[0]?.href).toBe('blob:template-csv')
    } finally {
      createElement.mockRestore()
      click.mockRestore()
      createObjectURL.mockRestore()
    }
  })

  it('shows an error when the CSV template download fails', async () => {
    const fake = makeFakeApi({ run: { current_step: 2 } })
    fake.api.downloadTemplate = vi.fn(async () => {
      throw new QuickBooksApiError(401, 'Sign in again to download the template.')
    })
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="template-link"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Sign in again to download the template.')
  })
})
