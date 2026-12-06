// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import type { BankRuleContactOption, BankRulePurchaseTaxCodeOption, BankRulesApi } from '@/banking/bankRulesApi'
import {
  BankStatementImportApiError,
  type BankStatementImportApi,
  type BankStatementOpenBill,
  type BankStatementImportResult,
  type BankStatementImportSummary,
  type BankStatementLine,
  type BankStatementMatchResult,
} from '@/banking/statementImportApi'
import { en } from '@/i18n/en'
import BankStatementImportsView from './BankStatementImportsView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function account(
  id: number,
  code: string,
  name: string,
  subtype: string,
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type: subtype === 'credit_card' ? 'liability' : 'asset',
    subtype,
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ACCOUNTS = [
  account(1, '1000', 'Chequing', 'bank'),
  account(2, '2100', 'Visa', 'credit_card'),
  account(7, '6000', 'Utilities', 'expense'),
]

function summary(overrides: Partial<BankStatementImportSummary> = {}): BankStatementImportSummary {
  return {
    id: 4,
    account_id: 1,
    source_format: 'ofx',
    original_filename: 'may.ofx',
    status: 'ready',
    statement_begin_date: '2026-05-01',
    statement_end_date: '2026-05-31',
    statement_begin_balance_cents: 0,
    statement_end_balance_cents: 12500,
    line_count: 2,
    matched_count: 1,
    created_count: 0,
    duplicate_count: 1,
    created: '2026-06-01 00:00:00.000Z',
    ...overrides,
  }
}

function line(overrides: Partial<BankStatementLine> = {}): BankStatementLine {
  return {
    id: 1,
    bank_statement_import_id: 9,
    account_id: 1,
    line_order: 1,
    txn_date: '2026-05-20',
    amount_cents: 12500,
    description: 'Daily sales',
    fingerprint: 'fp',
    balance_cents: null,
    match_status: 'matched',
    match_confidence: 100,
    match_reason: 'Exact amount and date.',
    matched_journal_line_id: 50,
    created_journal_entry_id: null,
    ...overrides,
  }
}

function needsMapping(overrides: Partial<BankStatementImportResult> = {}): BankStatementImportResult {
  return {
    id: 9,
    account_id: 1,
    source_format: 'csv',
    original_filename: 'bank.csv',
    size_bytes: 40,
    status: 'needs_mapping',
    statement_begin_balance_cents: null,
    statement_end_balance_cents: null,
    mapping: null,
    parse_meta: {
      headers: ['Booked', 'Label', 'Total'],
      sample_rows: [{ Booked: '2026-05-20', Label: 'Daily sales', Total: '125.00' }],
      diagnostics: [{ code: 'mapping_required', message: 'A column mapping is required.' }],
      date_format_ambiguous: true,
    },
    line_count: 0,
    matched_count: 0,
    created_count: 0,
    duplicate_count: 0,
    lines: [],
    ...overrides,
  }
}

function parsedImport(): BankStatementImportResult {
  return {
    ...needsMapping({
      id: 11,
      status: 'parsed',
      source_format: 'qfx',
      original_filename: 'june.qfx',
      line_count: 3,
      duplicate_count: 1,
      lines: [
        line({ id: 1, description: 'Daily sales', match_status: 'unmatched', match_confidence: null, match_reason: '' }),
        line({
          id: 2,
          description: 'Near deposit',
          match_status: 'matched',
          match_confidence: 85,
          match_reason: '4-day amount match.',
        }),
        line({
          id: 3,
          description: 'Already there',
          match_status: 'duplicate',
          match_confidence: null,
          match_reason: 'Already imported in a previous statement.',
          amount_cents: -500,
        }),
      ],
    }),
    parse_meta: { headers: [], diagnostics: [], sample_rows: [] },
  }
}

function makeFake() {
  const list = vi.fn(async (_slug: string, accountId?: number | null) => {
    if (accountId === 2) {
      return [summary({ id: 8, account_id: 2, original_filename: 'visa.csv', source_format: 'csv', status: 'parsed' })]
    }
    return [summary()]
  })
  const get = vi.fn(async (_slug: string, id: number) => (id === 11 ? parsedImport() : needsMapping({ id })))
  const preview = vi.fn(async () => needsMapping())
  const applyMapping = vi.fn(async () =>
    needsMapping({
      status: 'parsed',
      line_count: 1,
      lines: [line()],
    }),
  )
  const previewMatches = vi.fn(async (): Promise<BankStatementMatchResult> => ({
    import_id: 11,
    account_id: 1,
    account_currency: 'CAD',
    statement_currency: 'USD',
    currency_mismatch: true,
    status: 'parsed',
    date_tolerance_days: 4,
    persisted: false,
    summary: { total: 3, matched: 1, suggested: 1, unmatched: 0, duplicate: 1 },
    lines: [
      {
        line: line({
          id: 1,
          match_status: 'unmatched',
          match_confidence: null,
          match_reason: 'Statement currency does not match the bank account currency.',
        }),
      },
      {
        line: line({
          id: 2,
          description: 'Near deposit',
          match_status: 'suggested',
          match_confidence: 60,
          match_reason: 'Amount matches several nearby entries.',
        }),
        candidate: {
          journal_line_id: 50,
          journal_entry_id: 40,
          entry_no: 'JE-000040',
          entry_date: '2026-05-18',
          amount_cents: 12500,
          currency_code: 'CAD',
        },
      },
      {
        line: line({
          id: 3,
          description: 'Already there',
          match_status: 'duplicate',
          match_confidence: null,
          match_reason: 'Already imported in a previous statement.',
        }),
      },
    ],
  }))
  const persistMatches = vi.fn(async (): Promise<BankStatementMatchResult> => ({
    ...(await previewMatches()),
    persisted: true,
    status: 'ready',
  }))
  const countUnconfirmedSuggestions = vi.fn<BankStatementImportApi['countUnconfirmedSuggestions']>(async () => 0)
  const confirmMatches = vi.fn<BankStatementImportApi['confirmMatches']>(async () => {
    throw new Error('unexpected confirm')
  })
  const commit = vi.fn<BankStatementImportApi['commit']>(async () => {
    throw new Error('unexpected commit')
  })
  const recordLine = vi.fn<BankStatementImportApi['recordLine']>(async () => {
    throw new Error('unexpected record')
  })
  const listOpenBills = vi.fn<BankStatementImportApi['listOpenBills']>(async () => [])
  const api = {
    list,
    get,
    preview,
    applyMapping,
    previewMatches,
    persistMatches,
    countUnconfirmedSuggestions,
    confirmMatches,
    commit,
    recordLine,
    listOpenBills,
  } as unknown as BankStatementImportApi
  return {
    api,
    list,
    get,
    preview,
    applyMapping,
    previewMatches,
    persistMatches,
    countUnconfirmedSuggestions,
    confirmMatches,
    commit,
    recordLine,
    listOpenBills,
  }
}

async function mountView(
  fake: ReturnType<typeof makeFake>,
  path = '/acme/banking/imports',
    extras: {
    accounts?: AccountSummary[]
    contacts?: BankRuleContactOption[]
    purchaseTaxCodes?: BankRulePurchaseTaxCodeOption[]
    rules?: Pick<BankRulesApi, 'createFromStatementLine'>
  } = {},
) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/banking/imports', name: 'banking-statement-imports', component: BankStatementImportsView },
      { path: '/:company/banking/imports/:id', name: 'banking-statement-import', component: BankStatementImportsView },
      { path: '/:company/banking/reconcile', name: 'banking-reconcile', component: { template: '<div />' } },
      {
        path: '/:company/banking/reconciliations/:id',
        name: 'banking-reconciliation-show',
        component: { template: '<div />' },
      },
      { path: '/:company/banking/rules', name: 'banking-rules', component: { template: '<div />' } },
      { path: '/:company/banking', name: 'banking', component: { template: '<div />' } },
      { path: '/companies', name: 'companies', component: { template: '<div />' } },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en } })
  const wrapper = mount(BankStatementImportsView, {
    props: {
      api: fake.api,
      rules: {
        listOptions: vi.fn(async () => ({
          accounts: extras.accounts ?? ACCOUNTS,
          contacts: extras.contacts ?? [],
          purchase_tax_codes: extras.purchaseTaxCodes,
        })),
        createFromStatementLine: extras.rules?.createFromStatementLine ?? (async () => { throw new Error('Unexpected rule creation') }),
      },
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

async function chooseFile(wrapper: ReturnType<typeof mount>, testId: string, file: File): Promise<void> {
  const input = wrapper.get(`[data-testid="${testId}"]`)
  Object.defineProperty(input.element, 'files', { configurable: true, value: [file] })
  await input.trigger('change')
}

describe('BankStatementImportsView', () => {
  it('lists staged imports for the selected bank or credit-card account', async () => {
    rememberMe({
      id: 'user-1',
      email: 'ada@example.test',
      name: 'Ada',
      locale: 'en',
      audience: 'staff',
      companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
    })
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(wrapper.text()).toContain('Acme')
    expect(wrapper.get('[data-testid="statement-back"]').attributes('href')).toBe('/acme/banking')
    const options = wrapper.get('[data-testid="statement-account"]').text()
    expect(options).toContain('1000 — Chequing (Bank)')
    expect(options).toContain('2100 — Visa (Credit card)')
    expect(options).not.toContain('Utilities')
    expect(fake.list).toHaveBeenCalledWith('acme', 1)
    expect(wrapper.get('[data-testid="import-row-4"]').text()).toContain('may.ofx')
    expect(wrapper.get('[data-testid="import-status-4"]').text()).toBe('Ready for review')
    expect(wrapper.get('[data-testid="import-row-4"]').text()).toContain('1')

    await wrapper.get('[data-testid="statement-account"]').setValue('2')
    await flushPromises()
    expect(fake.list).toHaveBeenCalledWith('acme', 2)
    expect(wrapper.get('[data-testid="import-row-8"]').text()).toContain('visa.csv')
    expect(wrapper.text()).not.toContain('Import & reconcile')
  })

  it('stages a csv upload and resupplies the retained file with the mapping', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const file = new File(['Booked,Label,Total\n'], 'bank.csv', { type: 'text/csv' })

    await chooseFile(wrapper, 'statement-file', file)
    await wrapper.get('[data-testid="statement-upload-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.preview).toHaveBeenCalledWith(
      'acme',
      file,
      { account_id: 1, source_format: 'csv' },
      expect.any(String),
    )
    expect(wrapper.get('[data-testid="import-status"]').text()).toBe('Needs mapping')
    expect(wrapper.get('[data-testid="mapping-diagnostics"]').text()).toContain('A column mapping is required.')
    expect(wrapper.get('[data-testid="mapping-sample"]').text()).toContain('Daily sales')
    expect(wrapper.get('[data-testid="mapping-ambiguous-dates"]').text()).toContain('ambiguous')
    expect(wrapper.get('[data-testid="mapping-retained-file"]').text()).toContain('bank.csv')

    await wrapper.get('[data-testid="map-amount"]').setValue('Total')
    await wrapper.get('[data-testid="statement-mapping"]').trigger('submit')
    await flushPromises()

    expect(fake.applyMapping).toHaveBeenCalledWith(
      'acme',
      9,
      file,
      expect.objectContaining({
        mapping: expect.objectContaining({
          amountMode: 'single',
          dateColumn: 'Booked',
          descriptionColumns: ['Label'],
          amountColumn: 'Total',
          dateFormat: 'Y-m-d',
        }),
      }),
      expect.any(String),
    )
    expect(wrapper.get('[data-testid="import-status"]').text()).toBe('Parsed')
    expect(wrapper.find('[data-testid="persist-matches"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="commit-import"]').exists()).toBe(false)
  })

  it('asks for the original file again when a needs-mapping import is reopened', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/banking/imports/9')

    expect(wrapper.find('[data-testid="mapping-retained-file"]').exists()).toBe(false)
    await wrapper.get('[data-testid="map-amount"]').setValue('Total')
    await wrapper.get('[data-testid="statement-mapping"]').trigger('submit')
    await flushPromises()
    expect(fake.applyMapping).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="statement-form-error"]').text()).toContain('original statement file')

    const file = new File(['Booked,Label,Total\n'], 'bank.csv', { type: 'text/csv' })
    await chooseFile(wrapper, 'mapping-file', file)
    await wrapper.get('[data-testid="statement-mapping"]').trigger('submit')
    await flushPromises()
    expect(fake.applyMapping).toHaveBeenCalledWith('acme', 9, file, expect.any(Object), expect.any(String))
  })

  it('previews matches read-only and then saves duplicates, near matches, and currency mismatch', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11')

    expect(wrapper.get('[data-testid="import-status"]').text()).toBe('Parsed')
    expect(wrapper.text()).toContain('does not post journals')
    await wrapper.get('[data-testid="preview-matches"]').trigger('click')
    await flushPromises()

    expect(fake.previewMatches).toHaveBeenCalledWith('acme', 11)
    expect(fake.persistMatches).not.toHaveBeenCalled()
    expect(fake.confirmMatches).not.toHaveBeenCalled()
    expect(fake.commit).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="preview-separate"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="confirm-match-2"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="commit-import"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="currency-mismatch"]').text()).toContain('USD')
    expect(wrapper.get('[data-testid="currency-mismatch"]').text()).toContain('CAD')
    expect(wrapper.get('[data-testid="line-flag-currency-1"]').text()).toBe('Currency mismatch')
    expect(wrapper.get('[data-testid="line-flag-near-2"]').text()).toBe('Near match')
    expect(wrapper.get('[data-testid="line-flag-duplicate-3"]').text()).toBe('Duplicate')
    expect(wrapper.get('[data-testid="statement-line-2"]').text()).toContain('JE-000040')
    expect(wrapper.get('[data-testid="match-persisted"]').text()).toContain('not saved')

    await wrapper.get('[data-testid="date-tolerance"]').setValue('0')
    await wrapper.get('[data-testid="persist-matches"]').trigger('click')
    await flushPromises()

    expect(fake.persistMatches).toHaveBeenCalledWith('acme', 11, { date_tolerance_days: 0 })
    expect(wrapper.get('[data-testid="match-persisted"]').text()).toContain('Nothing was posted')
    expect(wrapper.text()).not.toMatch(/reconcile now/i)
  })

  it('creates a rule only after a category is chosen or a suggestion is confirmed', async () => {
    const categoryAccounts: AccountSummary[] = [
      account(1, '1000', 'Chequing', 'bank'),
      {
        ...account(7, '6000', 'Utilities', 'expense'),
        type: 'expense',
      },
      {
        ...account(8, '1200', 'Receivable', 'accounts_receivable'),
        type: 'asset',
      },
      {
        ...account(9, '6100', 'Closed', 'expense'),
        type: 'expense',
        active: false,
      },
    ]
    const vendor = {
      id: 3,
      display_name: 'Hydro',
      active: true,
      is_vendor: true,
    }
    const staged = parsedImport()
    staged.lines = [
      line({
        id: 1,
        description: 'Daily sales',
        match_status: 'unmatched',
        match_confidence: null,
        match_reason: '',
        matched_journal_line_id: null,
      }),
      line({
        id: 2,
        description: 'HYDRO BILL 8812',
        match_status: 'unmatched',
        match_confidence: null,
        match_reason: 'Categorized by rule.',
        matched_journal_line_id: null,
        suggested_account_id: 7,
        suggested_contact_id: 3,
      }),
    ]
    const reloaded = {
      ...staged,
      lines: staged.lines.map((row) =>
        row.id === 1
          ? { ...row, suggested_account_id: 7, match_status: 'matched' }
          : { ...row, match_status: 'matched' },
      ),
    }
    const fake = makeFake()
    let reads = 0
    fake.get.mockImplementation(async () => {
      reads += 1
      return reads === 1 ? staged : reloaded
    })
    const createFromStatementLine = vi.fn(async () => ({
      id: 15,
      name: 'Hydro',
      match_type: 'merchant_key',
      match_pattern: 'hydro bill',
      action_account_id: 7,
      action_contact_id: 3,
      priority: 0,
      is_active: true,
    }))
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: categoryAccounts,
      contacts: [vendor],
      rules: { createFromStatementLine },
    })

    expect(wrapper.find('[data-testid="line-make-rule-1"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="line-make-rule-2"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="line-category-2"]').text()).toContain('6000 — Utilities')
    expect(wrapper.get('[data-testid="line-category-2"]').text()).not.toContain('Receivable')
    expect(wrapper.get('[data-testid="line-category-2"]').text()).not.toContain('Closed')
    expect(wrapper.get('[data-testid="line-suggestion-2"]').text()).toContain('6000 — Utilities')
    expect(wrapper.get('[data-testid="line-status-2"]').text()).toBe('Unmatched')

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    expect(createFromStatementLine).not.toHaveBeenCalled()
    expect(fake.persistMatches).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="commit-import"]').exists()).toBe(false)

    await wrapper.get('[data-testid="line-make-rule-2"]').trigger('click')
    await flushPromises()

    expect(createFromStatementLine).toHaveBeenCalledWith('acme', {
      statement_line_id: 2,
      action_account_id: 7,
      action_contact_id: 3,
    })
    expect(wrapper.get('[data-testid="line-status-1"]').text()).toBe('Unmatched')
    expect(wrapper.get('[data-testid="line-status-2"]').text()).toBe('Unmatched')
    expect(wrapper.get('[data-testid="line-suggestion-1"]').text()).toContain('6000 — Utilities')
    expect(wrapper.text()).toContain('Nothing was posted')
    expect(fake.persistMatches).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="line-category-1"]').setValue('7')
    await wrapper.get('[data-testid="line-payee-1"]').setValue('')
    await wrapper.get('[data-testid="line-make-rule-1"]').trigger('click')
    await flushPromises()

    expect(createFromStatementLine).toHaveBeenLastCalledWith('acme', {
      statement_line_id: 1,
      action_account_id: 7,
      action_contact_id: 0,
    })
    expect(wrapper.get('[data-testid="line-status-1"]').text()).toBe('Unmatched')
  })

  it('confirms a saved journal match and commits it with the leave-unconfirmed choice', async () => {
    const ready = parsedImport()
    ready.status = 'ready'
    ready.lines = [
      line({
        id: 2,
        description: 'Near deposit',
        match_status: 'suggested',
        match_confidence: 60,
        match_reason: 'Amount matches an entry on a different date.',
        matched_journal_line_id: 50,
      }),
    ]
    const confirmed = {
      ...ready,
      lines: [
        {
          ...ready.lines[0],
          match_status: 'matched',
          match_reason: 'Confirmed match.',
          match_confidence: 100,
        },
      ],
    }
    const fake = makeFake()
    fake.get.mockResolvedValue(ready)
    fake.countUnconfirmedSuggestions.mockResolvedValue(1)
    fake.confirmMatches.mockResolvedValue({
      import: confirmed,
      confirmed_count: 1,
      confirmed_line_ids: [2],
    })
    const warning = new BankStatementImportApiError(
      409,
      'Confirm the backdated statement warning before continuing.',
      { data: { confirmation_required: true } },
    )
    fake.commit.mockRejectedValueOnce(warning).mockResolvedValue({
      import: { ...confirmed, status: 'committed' },
      reconciliation: { id: 77, account_id: 1, statement_date: '2026-05-31', status: 'in_progress' },
      reconciliation_reused: false,
      confirmed_line_ids: [2],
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
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11')

    expect(wrapper.get('[data-testid="statement-account"]').text()).not.toContain('Utilities')
    expect(wrapper.get('[data-testid="unconfirmed-count"]').text()).toContain('1')
    expect(wrapper.find('[data-testid="confirm-match-2"]').exists()).toBe(true)

    await wrapper.get('[data-testid="confirm-match-2"]').trigger('click')
    await flushPromises()
    expect(fake.confirmMatches).toHaveBeenCalledWith(
      'acme',
      11,
      [{ statement_line_id: 2, journal_line_id: 50 }],
      expect.any(String),
    )
    expect(wrapper.text()).toContain('Nothing was posted')
    expect(wrapper.find('[data-testid="confirm-match-2"]').exists()).toBe(false)

    await wrapper.get('[data-testid="leave-unconfirmed"]').setValue(true)
    await wrapper.get('[data-testid="commit-import"]').trigger('click')
    await flushPromises()

    expect(fake.commit).toHaveBeenCalledWith(
      'acme',
      11,
      { leave_unconfirmed: true },
      expect.any(String),
    )
    expect(wrapper.get('[data-testid="statement-warning"]').text()).toContain('warning date')
    expect(wrapper.find('[data-testid="committed-reconciliation-link"]').exists()).toBe(false)

    await wrapper.get('[data-testid="statement-warning-confirm"]').trigger('click')
    await flushPromises()

    expect(fake.commit).toHaveBeenLastCalledWith(
      'acme',
      11,
      { leave_unconfirmed: true, confirm_warnings: true },
      expect.any(String),
    )
    expect(wrapper.get('[data-testid="committed-reconciliation-workspace"]').attributes('href')).toBe(
      '/acme/banking/reconcile?account=1',
    )
    expect(wrapper.text()).not.toMatch(/reconcile now/i)
  })

  it('records a reviewable committed line and surfaces the deferred expense message', async () => {
    const committed = parsedImport()
    committed.status = 'committed'
    committed.lines = [
      line({
        id: 2,
        description: 'HYDRO BILL 8812',
        amount_cents: -2500,
        match_status: 'unmatched',
        match_confidence: null,
        match_reason: '',
        matched_journal_line_id: null,
        suggested_account_id: 7,
      }),
    ]
    const recorded = {
      ...committed.lines[0],
      match_status: 'created',
      created_journal_entry_id: 80,
    }
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.recordLine.mockImplementation(async (_slug: string, _id: number, body: { contact_id?: number }) => {
      if (body.contact_id) {
        throw new BankStatementImportApiError(422, 'This transaction requires an expense or bill payment.', {
          data: { branch: 'expense' },
        })
      }
      return {
        line: recorded,
        bank_statement_import_id: 11,
        journal_entry_id: 80,
        journal_entry_no: 'JE-000080',
        bank_journal_line_id: 90,
        contra_journal_line_id: 91,
        entry_date: '2026-05-20',
        account_currency: 'CAD',
        home_currency: 'CAD',
        amount_cents: -2500,
        home_amount_cents: -2500,
      }
    })
    const { wrapper, router } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
        { ...account(8, '1200', 'Receivable', 'accounts_receivable'), type: 'asset' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true }],
    })

    expect(wrapper.find('[data-testid="commit-import"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="committed-reconciliation-workspace"]').attributes('href')).toBe(
      '/acme/banking/reconcile?account=1',
    )
    expect(wrapper.get('[data-testid="line-category-2"]').text()).toContain('6000 — Utilities')
    expect(wrapper.get('[data-testid="line-category-2"]').text()).not.toContain('Receivable')
    expect(wrapper.get('[data-testid="statement-account"]').text()).not.toContain('Utilities')

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()

    expect(fake.recordLine).toHaveBeenCalledWith(
      'acme',
      2,
      { account_id: 7, contact_id: 3, remember_vendor_default: true },
      expect.any(String),
    )
    expect(wrapper.text()).toContain('This transaction requires an expense or bill payment.')
    expect(router.currentRoute.value.path).toBe('/acme/banking/imports/11')
    expect(wrapper.find('a[href*="purchases"]').exists()).toBe(false)
    expect(wrapper.find('a[href*="expense"]').exists()).toBe(false)

    await wrapper.get('[data-testid="line-payee-2"]').setValue('')
    fake.recordLine.mockRejectedValueOnce(new BankStatementImportApiError(0, 'network'))
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    const failedKey = fake.recordLine.mock.lastCall?.[3]
    expect(failedKey).toEqual(expect.any(String))

    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenLastCalledWith('acme', 2, { account_id: 7 }, failedKey)
    expect(wrapper.text()).toContain('JE-000080')
    expect(wrapper.find('[data-testid="record-line-2"]').exists()).toBe(false)
  })

  it('pays an exact split without a category and keeps the idempotency key', async () => {
    const committed = committedOutflow()
    committed.lines[0].suggested_contact_id = 3
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.listOpenBills.mockResolvedValue([
      openBill({ id: 8, open_balance_cents: 2500 }),
      openBill({ id: 9, bill_no: 'BILL-9', due_date: '2026-05-25', open_balance_cents: 4000 }),
    ])
    const recorded = {
      ...committed.lines[0],
      match_status: 'created',
      created_journal_entry_id: 80,
    }
    fake.recordLine.mockRejectedValueOnce(new BankStatementImportApiError(0, 'network'))
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true }],
    })

    expect(fake.listOpenBills).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="load-open-bills-2"]').trigger('click')
    await flushPromises()
    expect(fake.listOpenBills).toHaveBeenCalledWith('acme', 2, 3)
    expect(wrapper.get('[data-testid="open-bill-2-8"]').text()).toContain('BILL-8')
    expect(wrapper.get('[data-testid="open-bill-2-8"]').text()).toContain('25.00')
    expect(wrapper.find('[data-testid="full-bill-2-8"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="full-bill-2-9"]').exists()).toBe(false)

    await wrapper.get('[data-testid="bill-allocation-2-9"]').setValue('1.234')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="bill-pay-error-2"]').text()).toContain('two decimals')

    await wrapper.get('[data-testid="bill-allocation-2-8"]').setValue('10.00')
    await wrapper.get('[data-testid="bill-allocation-2-9"]').setValue('15.00')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    const failedKey = fake.recordLine.mock.lastCall?.[3]
    expect(fake.recordLine).toHaveBeenCalledWith(
      'acme',
      2,
      {
        contact_id: 3,
        bill_allocations: [
          { bill_id: 8, amount_cents: 1000 },
          { bill_id: 9, amount_cents: 1500 },
        ],
      },
      failedKey,
    )

    fake.recordLine.mockResolvedValueOnce({
      line: recorded,
      bank_statement_import_id: 11,
      journal_entry_id: 80,
      journal_entry_no: 'JE-000080',
      bill_payment_id: 15,
      bill_payment_no: 'BP-000015',
      bank_journal_line_id: 90,
      contra_journal_line_id: 91,
      entry_date: '2026-05-20',
      account_currency: 'CAD',
      home_currency: 'CAD',
      amount_cents: -2500,
      home_amount_cents: 2500,
    })
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenLastCalledWith(
      'acme',
      2,
      {
        contact_id: 3,
        bill_allocations: [
          { bill_id: 8, amount_cents: 1000 },
          { bill_id: 9, amount_cents: 1500 },
        ],
      },
      failedKey,
    )
    expect(wrapper.text()).toContain('BP-000015')
    expect(wrapper.text()).toContain('JE-000080')
  })

  it('posts a single full bill, confirms a backdated warning, and drops a stale balance', async () => {
    const committed = committedOutflow()
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    const fullBill = openBill({ id: 8, open_balance_cents: 2500 })
    fake.listOpenBills.mockResolvedValue([fullBill])
    fake.recordLine
      .mockRejectedValueOnce(
        new BankStatementImportApiError(409, 'Confirm the backdated statement warning before continuing.', {
          data: { confirmation_required: true },
        }),
      )
      .mockResolvedValueOnce({
        line: { ...committed.lines[0], match_status: 'created', created_journal_entry_id: 81 },
        bank_statement_import_id: 11,
        journal_entry_id: 81,
        journal_entry_no: 'JE-000081',
        bill_payment_no: 'BP-000016',
        bank_journal_line_id: 92,
        contra_journal_line_id: 93,
        entry_date: '2026-05-20',
        account_currency: 'CAD',
        home_currency: 'CAD',
        amount_cents: -2500,
        home_amount_cents: 2500,
      })
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true }],
    })

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await flushPromises()
    await wrapper.get('[data-testid="full-bill-2-8"]').trigger('change')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="statement-warning"]').text()).toContain('warning date')

    await wrapper.get('[data-testid="statement-warning-confirm"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenLastCalledWith(
      'acme',
      2,
      { account_id: 7, contact_id: 3, bill_id: 8, confirm_warnings: true },
      expect.any(String),
    )
    expect(fake.recordLine.mock.calls[0]?.[2]).toEqual({ account_id: 7, contact_id: 3, bill_id: 8 })
    expect(fake.recordLine.mock.calls[0]?.[3]).not.toBe(fake.recordLine.mock.calls[1]?.[3])
  })

  it('clears allocations when the payee or statement changes and ignores a stale bill list', async () => {
    const committed = committedOutflow()
    const other = committedOutflow()
    other.id = 12
    other.lines = [
      line({
        id: 2,
        description: 'Other outflow',
        amount_cents: -2500,
        match_status: 'unmatched',
        match_confidence: null,
        match_reason: '',
        matched_journal_line_id: null,
        suggested_account_id: 7,
      }),
    ]
    let releaseFirst: (bills: BankStatementOpenBill[]) => void = () => {}
    const firstBills = new Promise<BankStatementOpenBill[]>((resolve) => {
      releaseFirst = resolve
    })
    const fake = makeFake()
    fake.get.mockImplementation(async (_slug: string, id: number) => (id === 12 ? other : committed))
    fake.listOpenBills.mockImplementation(async (_slug: string, _lineId: number, contactId: number) => {
      if (contactId === 3) {
        return firstBills
      }
      return [openBill({ id: 21, bill_no: 'FRESH-21', open_balance_cents: 2500 })]
    })
    const { wrapper, router } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [account(1, '1000', 'Chequing', 'bank'), { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' }],
      contacts: [
        { id: 3, display_name: 'Hydro', active: true, is_vendor: true },
        { id: 4, display_name: 'Gas Co', active: true, is_vendor: true },
      ],
    })

    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('4')
    await flushPromises()
    expect(wrapper.get('[data-testid="open-bill-2-21"]').text()).toContain('FRESH-21')
    releaseFirst([openBill({ id: 8, bill_no: 'STALE-8', open_balance_cents: 2500 })])
    await flushPromises()
    expect(wrapper.text()).not.toContain('STALE-8')
    expect(wrapper.get('[data-testid="open-bill-2-21"]').text()).toContain('FRESH-21')

    await wrapper.get('[data-testid="bill-allocation-2-21"]').setValue('25.00')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('4')
    await flushPromises()
    expect((wrapper.get('[data-testid="bill-allocation-2-21"]').element as HTMLInputElement).value).toBe('')

    await router.push('/acme/banking/imports/12')
    await flushPromises()
    expect((wrapper.get('[data-testid="line-payee-2"]').element as HTMLSelectElement).value).toBe('')
    expect(wrapper.find('[data-testid="open-bills-2"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="bill-allocation-2-21"]').exists()).toBe(false)
  })

  it('reloads bills when a recorded payment is rejected for a changed balance', async () => {
    const committed = committedOutflow()
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.listOpenBills
      .mockResolvedValueOnce([openBill({ id: 8, open_balance_cents: 2500 })])
      .mockResolvedValueOnce([openBill({ id: 8, open_balance_cents: 1000 })])
    fake.recordLine.mockRejectedValue(
      new BankStatementImportApiError(409, 'The statement conflicts with the staged import or an earlier request.', null),
    )
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true }],
    })

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await flushPromises()
    await wrapper.get('[data-testid="full-bill-2-8"]').trigger('change')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="bill-pay-error-2"]').text()).toContain('balance changed')
    expect(wrapper.get('[data-testid="open-bill-2-8"]').text()).toContain('10.00')
    expect((wrapper.get('[data-testid="full-bill-none-2"]').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.text()).not.toContain('conflicts with the staged import')
  })

  it('records suggested purchase tax on an outflow and replays the same expense request', async () => {
    const committed = committedOutflow()
    committed.lines[0].suggested_tax_code_id = 701
    committed.lines[0].suggested_secondary_tax_code_id = 702
    const recorded = {
      ...committed.lines[0],
      match_status: 'created',
      created_journal_entry_id: 80,
    }
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.recordLine
      .mockRejectedValueOnce(new BankStatementImportApiError(0, 'network'))
      .mockResolvedValueOnce({
        line: recorded,
        bank_statement_import_id: 11,
        journal_entry_id: 80,
        journal_entry_no: 'JE-000080',
        expense_id: 44,
        bank_journal_line_id: 90,
        contra_journal_line_id: 91,
        entry_date: '2026-05-20',
        account_currency: 'CAD',
        home_currency: 'CAD',
        amount_cents: -2500,
        home_amount_cents: -2500,
      })
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true, default_tax_code_id: 702 }],
      purchaseTaxCodes: [
        { id: 702, code: 'QST', name: 'Provincial', rate: '9.975', is_recoverable: true },
        { id: 701, code: 'GST', name: 'Federal', rate: '5', is_recoverable: true },
      ],
    })

    const primary = wrapper.get('[data-testid="line-tax-2"]')
    expect((primary.element as HTMLSelectElement).value).toBe('701')
    expect(primary.text()).toContain('GST — Federal')
    expect(primary.text().indexOf('GST')).toBeLessThan(primary.text().indexOf('QST'))
    expect((wrapper.get('[data-testid="line-secondary-tax-2"]').element as HTMLSelectElement).value).toBe('702')
    expect(wrapper.get('[data-testid="line-secondary-tax-2"]').get('option[value="701"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="line-tax-hint-2"]').text()).toContain('Suggested tax: GST — Federal, QST — Provincial')

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await wrapper.get('[data-testid="remember-vendor-default-2"]').setValue(false)
    await wrapper.get('[data-testid="line-secondary-tax-2"]').setValue('')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    const failedKey = fake.recordLine.mock.lastCall?.[3]
    const expenseBody = {
      account_id: 7,
      contact_id: 3,
      tax_code_id: 701,
      remember_vendor_default: false,
    }
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 2, expenseBody, failedKey)

    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenLastCalledWith('acme', 2, expenseBody, failedKey)
    expect(wrapper.text()).toContain('expense 44')
    expect(wrapper.text()).toContain('JE-000080')
    expect(wrapper.find('[data-testid="record-line-2"]').exists()).toBe(false)
  })

  it('keeps an explicit tax override and omits tax when the line pays a bill', async () => {
    const committed = committedOutflow()
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.listOpenBills.mockResolvedValue([openBill({ id: 8, open_balance_cents: 2500 })])
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [
        { id: 3, display_name: 'Hydro', active: true, is_vendor: true, default_tax_code_id: 701 },
        { id: 4, display_name: 'Gas Co', active: true, is_vendor: true, default_tax_code_id: 702 },
      ],
      purchaseTaxCodes: [
        { id: 701, code: 'GST', name: 'Federal', rate: '5', is_recoverable: true },
        { id: 702, code: 'QST', name: 'Provincial', rate: '9.975', is_recoverable: true },
      ],
    })

    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await flushPromises()
    expect((wrapper.get('[data-testid="line-tax-2"]').element as HTMLSelectElement).value).toBe('701')
    expect(wrapper.get('[data-testid="line-tax-hint-2"]').text()).toContain("Hydro's default")
    await wrapper.get('[data-testid="line-payee-2"]').setValue('4')
    await flushPromises()
    expect((wrapper.get('[data-testid="line-tax-2"]').element as HTMLSelectElement).value).toBe('702')
    await wrapper.get('[data-testid="line-tax-2"]').setValue('')
    await wrapper.get('[data-testid="line-payee-2"]').setValue('3')
    await flushPromises()
    expect((wrapper.get('[data-testid="line-tax-2"]').element as HTMLSelectElement).value).toBe('')
    expect(wrapper.find('[data-testid="line-tax-hint-2"]').exists()).toBe(false)

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="full-bill-2-8"]').trigger('change')
    expect(wrapper.find('[data-testid="line-tax-2"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="remember-vendor-default-2"]').exists()).toBe(false)
    fake.recordLine.mockResolvedValueOnce({
      line: { ...committed.lines[0], match_status: 'created', created_journal_entry_id: 81 },
      bank_statement_import_id: 11,
      journal_entry_id: 81,
      journal_entry_no: 'JE-000081',
      bill_payment_no: 'BP-000016',
      bank_journal_line_id: 92,
      contra_journal_line_id: 93,
      entry_date: '2026-05-20',
      account_currency: 'CAD',
      home_currency: 'CAD',
      amount_cents: -2500,
      home_amount_cents: 2500,
    })
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith(
      'acme',
      2,
      { account_id: 7, contact_id: 3, bill_id: 8 },
      expect.any(String),
    )
  })

  it('refuses a filed tax period and leaves tax off inflows', async () => {
    const committed = committedOutflow()
    committed.lines.push(
      line({
        id: 5,
        description: 'Customer deposit',
        amount_cents: 2500,
        match_status: 'unmatched',
        match_confidence: null,
        match_reason: '',
        matched_journal_line_id: null,
        suggested_account_id: 7,
        suggested_tax_code_id: 701,
      }),
    )
    const fake = makeFake()
    fake.get.mockResolvedValue(committed)
    fake.recordLine.mockImplementation(async (_slug: string, id: number) => {
      if (id === 5) {
        return {
          line: { ...committed.lines[1], match_status: 'created', created_journal_entry_id: 82 },
          bank_statement_import_id: 11,
          journal_entry_id: 82,
          journal_entry_no: 'JE-000082',
          bank_journal_line_id: 94,
          contra_journal_line_id: 95,
          entry_date: '2026-05-20',
          account_currency: 'CAD',
          home_currency: 'CAD',
          amount_cents: 2500,
          home_amount_cents: 2500,
        }
      }
      throw new BankStatementImportApiError(
        409,
        'The tax return covering this transaction has already been filed.',
        null,
      )
    })
    const { wrapper } = await mountView(fake, '/acme/banking/imports/11', {
      accounts: [
        account(1, '1000', 'Chequing', 'bank'),
        { ...account(7, '6000', 'Utilities', 'expense'), type: 'expense' },
      ],
      contacts: [{ id: 3, display_name: 'Hydro', active: true, is_vendor: true }],
      purchaseTaxCodes: [{ id: 701, code: 'GST', name: 'Federal', rate: '5', is_recoverable: true }],
    })

    expect(wrapper.find('[data-testid="line-tax-5"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="remember-vendor-default-5"]').exists()).toBe(false)
    await wrapper.get('[data-testid="line-confirm-category-5"]').trigger('click')
    await wrapper.get('[data-testid="line-payee-5"]').setValue('3')
    await wrapper.get('[data-testid="record-line-5"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith(
      'acme',
      5,
      { account_id: 7, contact_id: 3 },
      expect.any(String),
    )

    await wrapper.get('[data-testid="line-confirm-category-2"]').trigger('click')
    await wrapper.get('[data-testid="line-tax-2"]').setValue('701')
    await wrapper.get('[data-testid="record-line-2"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenLastCalledWith(
      'acme',
      2,
      { account_id: 7, tax_code_id: 701 },
      expect.any(String),
    )
    expect(wrapper.get('[data-testid="line-tax-error-2"]').text()).toContain('already been filed')
    expect(wrapper.get('[data-testid="line-status-5"]').text()).toBe('Created')
    expect(wrapper.find('[data-testid="record-line-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="record-line-5"]').exists()).toBe(false)
  })
})

function openBill(overrides: Partial<BankStatementOpenBill> = {}): BankStatementOpenBill {
  return {
    id: 8,
    bill_no: 'BILL-8',
    bill_type: 'vendor',
    due_date: '2026-05-20',
    open_balance_cents: 2500,
    ...overrides,
  }
}

function committedOutflow(): BankStatementImportResult {
  const committed = parsedImport()
  committed.status = 'committed'
  committed.lines = [
    line({
      id: 2,
      description: 'HYDRO BILL 8812',
      amount_cents: -2500,
      match_status: 'unmatched',
      match_confidence: null,
      match_reason: '',
      matched_journal_line_id: null,
      suggested_account_id: 7,
    }),
  ]
  return committed
}
