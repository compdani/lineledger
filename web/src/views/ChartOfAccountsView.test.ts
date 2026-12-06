// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type DOMWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import {
  AccountingApiError,
  type AccountSavePayload,
  type AccountSummary,
  type AccountingApi,
} from '@/accounting/api'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import { en } from '@/i18n/en'
import type { QuickBooksApi, QuickBooksChartResult } from '@/quickbooks/api'
import ChartOfAccountsView from './ChartOfAccountsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function account(
  id: number,
  code: string,
  name: string,
  overrides: Partial<AccountSummary> = {},
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type: 'asset',
    subtype: 'bank',
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    default_tax_code_id: 0,
    updated: '2026-01-01 00:00:00.000Z',
    ...overrides,
  }
}

function savedFrom(id: number, payload: AccountSavePayload): AccountSummary {
  return {
    id,
    parent_id: payload.parent_id,
    code: payload.code,
    name: payload.name,
    type: 'asset',
    subtype: payload.subtype,
    normal_balance: 'debit',
    description: payload.description,
    active: payload.active,
    system: false,
    balance_cents: 0,
    default_tax_code_id: payload.default_tax_code_id ?? 0,
    updated: '2026-02-01 00:00:00.000Z',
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
  created_ids: [150],
  summary: { ...CHART_PREVIEW.summary, created: 1, would_create: 0 },
}

const COMMAND = {
  entry_id: 1,
  entry_no: 'JE-000001',
  revision: 1,
  posted: false,
  reversal_id: 0,
  replayed: false,
}

function makeFake(initial: AccountSummary[]) {
  let accounts = clone(initial)
  let nextId = 100

  const quickBooks = {
    uploadChart: vi.fn(async (_slug: string, mode: 'preview' | 'commit') => {
      if (mode === 'commit') {
        accounts = [...accounts, account(nextId++, '1500', 'Imported', { subtype: 'current_asset' })]
        return clone(CHART_COMMIT)
      }
      return clone(CHART_PREVIEW)
    }),
  } as unknown as QuickBooksApi

  const api: AccountingApi = {
    listAccounts: vi.fn(async () => ({ items: clone(accounts), next_after: null })),
    listAllAccounts: vi.fn(async () => clone(accounts)),
    createAccount: vi.fn(async (_slug: string, payload: AccountSavePayload) => {
      const created = savedFrom(nextId++, payload)
      accounts = [...accounts, created]
      return clone(created)
    }),
    updateAccount: vi.fn(async (_slug: string, id: number, payload: AccountSavePayload) => {
      const previous = accounts.find((entry) => entry.id === id)
      if (!previous) {
        throw new AccountingApiError(404, 'missing')
      }
      const saved: AccountSummary = {
        ...previous,
        code: payload.code,
        name: payload.name,
        subtype: payload.subtype,
        description: payload.description,
        parent_id: payload.parent_id,
        active: payload.active,
        updated: '2026-03-01 00:00:00.000Z',
      }
      accounts = accounts.map((entry) => (entry.id === id ? saved : entry))
      return clone(saved)
    }),
    mergeAccount: vi.fn(async (_slug: string, id: number, targetId: number) => {
      const survivor = accounts.find((entry) => entry.id === targetId)
      if (!survivor) {
        throw new AccountingApiError(404, 'missing')
      }
      accounts = accounts.filter((entry) => entry.id !== id)
      return { survivor: clone(survivor), loser_id: id, moved: { 'invoice_lines.account': 2 } }
    }),
    listJournals: vi.fn(async () => ({ items: [], next_before: null })),
    getJournal: vi.fn(async (_slug: string, id: number) => ({
      id,
      entry_no: `JE-${String(id).padStart(6, '0')}`,
      date: '2026-01-01',
      memo: '',
      revision: 1,
      posted: false,
      voided: false,
      lines: [],
    })),
    createJournal: vi.fn(async () => clone(COMMAND)),
    updateJournal: vi.fn(async () => clone(COMMAND)),
    runJournalAction: vi.fn(async () => clone(COMMAND)),
    getTrialBalance: vi.fn(async () => ({
      as_of: '2026-01-01',
      accounts: [],
      total_debit_cents: 0,
      total_credit_cents: 0,
    })),
  }

  return { api, quickBooks, getAccounts: () => accounts }
}

async function mountView(
  api: AccountingApi,
  quickBooks: QuickBooksApi,
  path = '/acme/accounting/accounts',
  locks?: import('@/editlock/api').EditLocksApi,
) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/:company/accounting/accounts',
        name: 'accounting-accounts',
        component: ChartOfAccountsView,
      },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ChartOfAccountsView, {
    props: {
      api,
      quickBooksApi: quickBooks,
      ...(locks ? { locks } : {}),
      taxApi: {
        listTaxCodes: async () => ({
          items: [
            {
              id: 7,
              tax_agency_id: 1,
              code: 'GST',
              name: 'Goods and services tax',
              rate: '5.00000',
              is_recoverable: true,
              is_active: true,
            },
          ],
        }),
      },
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

async function selectFile(
  input: Omit<DOMWrapper<HTMLInputElement>, 'exists'>,
  file: File,
): Promise<void> {
  Object.defineProperty(input.element, 'files', { configurable: true, value: [file] })
  await input.trigger('change')
}

describe('ChartOfAccountsView', () => {
  it('lists accounts in code order with parent indentation, badges, and formatted balances', async () => {
    const fake = makeFake([
      account(2, '1100', 'Trade receivables', { parent_id: 1, subtype: 'accounts_receivable' }),
      account(1, '1000', 'Cash', { balance_cents: 123456 }),
      account(3, '9000', 'System clearing', { system: true, active: false, code: '9000' }),
    ])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    const groups = wrapper.findAll('th[scope="rowgroup"]').map(group => group.text())
    expect(groups).toContain('Assets')
    const rows = wrapper.findAll('tr[data-testid^="account-row-"]')
    expect(rows).toHaveLength(3)
    expect(rows[0].text()).toContain('1000')
    expect(rows[0].text()).toContain('1,234.56')
    expect(rows[1].text()).toContain('1100')
    expect(rows[1].attributes('data-depth')).toBe('1')
    expect(rows[2].text()).toContain('System')
    expect(rows[2].text()).toContain('Inactive')
    expect(wrapper.text()).toContain('Active')
  })

  it('toggles optional columns, remembers the choices, and totals visible descendants', async () => {
    const fake = makeFake([
      account(1, '1000', 'Cash', { balance_cents: 5000, description: 'Cash on hand' }),
      account(2, '1010', 'Drawer', { parent_id: 1, balance_cents: 2200 }),
      account(3, '1020', 'Coins', { parent_id: 2, balance_cents: 300 }),
      account(4, '1200', 'Other assets', { balance_cents: 9500 }),
    ])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)
    const key = 'lineledger.account-columns::acme'
    const trigger = wrapper.get('[data-testid="accounts-columns-button"]')
    const table = wrapper.get('[data-testid="accounts-table"]')
    const rollup = '[data-testid="account-rollup-balance"]'
    try {
      expect(wrapper.get('[data-testid="account-row-1"]').get(rollup).text()).toBe('75.00 incl. sub-accounts')
      expect(wrapper.get('[data-testid="account-row-2"]').get(rollup).text()).toBe('25.00 incl. sub-accounts')
      expect(table.text()).not.toContain('Cash on hand')
      await trigger.trigger('click')
      await wrapper.get('[data-testid="accounts-column-description"]').setValue(true)
      await wrapper.get('[data-testid="accounts-column-id"]').setValue(true)
      await wrapper.get('[data-testid="accounts-column-balance"]').setValue(false)
      expect(trigger.attributes('aria-expanded')).toBe('true')
      expect(table.text()).toContain('Cash on hand')
      expect(table.get('thead').text()).toContain('Account ID (API)')
      expect(table.find(rollup).exists()).toBe(false)
      await wrapper.get('[data-testid="accounts-column-id"]').trigger('keydown', { key: 'Escape' })
      expect(trigger.attributes('aria-expanded')).toBe('false')
      const menu = wrapper.findAllComponents(UiDropdown).find((dropdown) => dropdown.find('[data-testid="accounts-columns-button"]').exists())!
      menu.vm.$emit('toggle')
      await flushPromises()
      expect(trigger.attributes('aria-expanded')).toBe('true')
      menu.vm.$emit('close')
      await flushPromises()
      expect(trigger.attributes('aria-expanded')).toBe('false')
      const { wrapper: reopened } = await mountView(fake.api, fake.quickBooks)
      try {
        expect(reopened.get('[data-testid="accounts-table"]').text()).toContain('Cash on hand')
        expect(reopened.find(rollup).exists()).toBe(false)
      } finally {
        reopened.unmount()
      }
      await trigger.trigger('click')
      await wrapper.get('[data-testid="accounts-column-balance"]').setValue(true)
      await wrapper.get('[data-testid="accounts-search"]').setValue('Cash')
      expect(table.find(rollup).exists()).toBe(false)
      expect(wrapper.get('[data-testid="account-row-3"]').attributes('data-depth')).toBe('0')
    } finally {
      localStorage.removeItem(key)
      wrapper.unmount()
    }
  })

  it('creates an account with the exact payload and refreshes the table', async () => {
    const fake = makeFake([account(1, '1000', 'Cash')])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="new-account"]').trigger('click')
    await wrapper.get('#account-code').setValue('1200')
    await wrapper.get('#account-name').setValue('Prepaid expenses')
    await wrapper.get('#account-subtype').setValue('current_asset')
    await wrapper.get('#account-parent').setValue('1')
    await wrapper.get('#account-description').setValue('Prepaid')
    await wrapper.get('[data-testid="account-default-tax"]').setValue('7')
    await wrapper.get('[data-testid="account-active"]').setValue(false)
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createAccount).toHaveBeenCalledWith('acme', {
      code: '1200',
      name: 'Prepaid expenses',
      subtype: 'current_asset',
      description: 'Prepaid',
      parent_id: 1,
      active: false,
      default_tax_code_id: 7,
      cash_flow_activity: '',
      use_in_transfers: false,
      use_for_expenses: false,
    })
    expect(wrapper.text()).toContain('Account 1200 created.')
    expect(wrapper.text()).toContain('Prepaid expenses')
    expect(wrapper.find('[data-testid="account-form"]').exists()).toBe(false)
  })

  it('offers an enabled foreign currency on Bank / Credit Card and locks it after activity', async () => {
    const fake = makeFake([
      account(1, '1000', 'Cash'),
      account(2, '1200', 'EUR Operating', { subtype: 'bank', currency_code: 'EUR', has_activity: true }),
    ])
    fake.api.listAccounts = vi.fn(async () => ({
      items: fake.getAccounts(),
      next_after: null,
      multicurrency_enabled: true,
      currency_options: ['EUR', 'GBP'],
      home_currency_code: 'USD',
      today: '2026-11-29',
    }))
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="new-account"]').trigger('click')
    expect(wrapper.find('[data-testid="account-currency"]').exists()).toBe(false)
    await wrapper.get('#account-code').setValue('1300')
    await wrapper.get('#account-name').setValue('GBP Operating')
    await wrapper.get('#account-subtype').setValue('bank')
    const currency = wrapper.get('[data-testid="account-currency"]')
    expect(currency.text()).toContain('GBP')
    expect(currency.text()).not.toContain('JPY')
    await currency.setValue('GBP')
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createAccount).toHaveBeenCalledWith('acme', expect.objectContaining({
      code: '1300',
      subtype: 'bank',
      currency_code: 'GBP',
    }))

    // An account that already carries a journal line shows the stored code but
    // cannot change it.
    await wrapper.get('[data-testid="account-row-2"] [data-testid="account-row-actions"] button').trigger('click')
    await wrapper.get('[data-testid="account-row-2"] [data-testid="edit-account"]').trigger('click')
    const locked = wrapper.get('[data-testid="account-currency"]')
    expect((locked.element as HTMLSelectElement).value).toBe('EUR')
    expect((locked.element as HTMLSelectElement).disabled).toBe(true)
  })

  it('saves the transfer and expense opt-ins and the cash-flow override', async () => {
    const fake = makeFake([account(1, '1000', 'Cash')])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="new-account"]').trigger('click')
    await wrapper.get('#account-code').setValue('2400')
    await wrapper.get('#account-name').setValue('Shareholder Loan')
    await wrapper.get('#account-subtype').setValue('current_liability')
    await wrapper.get('[data-testid="account-use-in-transfers"]').setValue(true)
    await wrapper.get('[data-testid="account-use-for-expenses"]').setValue(true)
    await wrapper.get('[data-testid="account-cash-flow"]').setValue('investing')
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createAccount).toHaveBeenCalledWith('acme', expect.objectContaining({
      code: '2400',
      subtype: 'current_liability',
      use_in_transfers: true,
      use_for_expenses: true,
      cash_flow_activity: 'investing',
    }))
  })

  it('posts an opening balance in the same save, using company today', async () => {
    const fake = makeFake([account(1, '1000', 'Cash')])
    fake.api.listAccounts = vi.fn(async () => ({
      items: fake.getAccounts(),
      next_after: null,
      multicurrency_enabled: false,
      currency_options: [],
      home_currency_code: 'USD',
      today: '2026-11-29',
    }))
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="new-account"]').trigger('click')
    await wrapper.get('#account-code').setValue('1610')
    await wrapper.get('#account-name').setValue('Equipment')
    await wrapper.get('#account-subtype').setValue('fixed_asset')
    expect((wrapper.get('[data-testid="account-opening-date"]').element as HTMLInputElement).value).toBe('2026-11-29')
    await wrapper.get('[data-testid="account-opening-balance"]').setValue('5000.00')
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createAccount).toHaveBeenCalledWith('acme', expect.objectContaining({
      code: '1610',
      subtype: 'fixed_asset',
      opening_balance_cents: 500000,
      opening_balance_as_of: '2026-11-29',
    }))
  })

  it('edits an account and sends expected_updated from the loaded row', async () => {
    const fake = makeFake([
      account(1, '1000', 'Cash'),
      account(2, '1100', 'Receivables', { updated: '2026-01-02 03:04:05.000Z' }),
    ])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="account-row-2"] [data-testid="account-row-actions"] button').trigger('click')
    await wrapper.get('[data-testid="account-row-2"] [data-testid="edit-account"]').trigger('click')
    expect((wrapper.get('#account-code').element as HTMLInputElement).value).toBe('1100')

    await wrapper.get('#account-name').setValue('Trade receivables')
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.updateAccount).toHaveBeenCalledWith(
      'acme',
      2,
      expect.objectContaining({
        expected_updated: '2026-01-02 03:04:05.000Z',
        code: '1100',
        name: 'Trade receivables',
        active: true,
      }),
    )
    expect(wrapper.text()).toContain('Account 1100 updated.')
  })

  it('blocks editing while another staff member holds the lease and offers take over', async () => {
    const fake = makeFake([account(1, '1000', 'Cash', { record_id: 'rec-acc-1' })])
    const locks = {
      acquire: vi
        .fn()
        .mockResolvedValueOnce({
          acquired: false,
          holder_name: 'Rae',
          message: 'Rae is editing this account. Try again when they are done.',
        })
        .mockResolvedValueOnce({
          acquired: true,
          token: 't'.repeat(40),
          version: 'v'.repeat(20),
        }),
      heartbeat: vi.fn(async () => ({ status: 'held' as const })),
      release: vi.fn(async () => undefined),
    }
    const { wrapper } = await mountView(fake.api, fake.quickBooks, undefined, locks)

    await wrapper.get('[data-testid="account-row-1"] [data-testid="account-row-actions"] button').trigger('click')
    await wrapper.get('[data-testid="account-row-1"] [data-testid="edit-account"]').trigger('click')
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'accounts', 'rec-acc-1', false)
    expect(wrapper.find('[data-testid="account-form"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="account-lock-banner"]').text()).toContain('Rae is editing this account')

    await wrapper.get('[data-testid="account-take-over"]').trigger('click')
    await flushPromises()

    expect(locks.acquire).toHaveBeenLastCalledWith('acme', 'accounts', 'rec-acc-1', true)
    expect(wrapper.find('[data-testid="account-form"]').exists()).toBe(true)
    expect((wrapper.get('#account-code').element as HTMLInputElement).value).toBe('1000')
  })

  it('merges an account after an explicit confirmation', async () => {
    const fake = makeFake([
      account(1, '1200', 'Legacy receivable', { subtype: 'accounts_receivable' }),
      account(2, '1100', 'Accounts receivable', { subtype: 'accounts_receivable' }),
    ])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)

    await wrapper.get('[data-testid="account-row-1"] [data-testid="account-row-actions"] button').trigger('click')
    await wrapper.get('[data-testid="account-row-1"] [data-testid="merge-account"]').trigger('click')
    expect(wrapper.get('[data-testid="account-merge-dialog"]').text()).toContain('Legacy receivable')
    await wrapper.get('[data-testid="account-merge-target"]').setValue('2')
    await wrapper.get('[data-testid="account-merge-confirm"]').setValue(true)
    await wrapper.get('[data-testid="submit-account-merge"]').trigger('click')
    await flushPromises()

    expect(fake.api.mergeAccount).toHaveBeenCalledWith('acme', 1, 2)
    expect(wrapper.find('[data-testid="account-row-1"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Account 1200 merged into 1100.')
  })

  it('keeps the form open and explains a 409 conflict', async () => {
    const fake = makeFake([account(1, '1000', 'Cash')])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)
    vi.mocked(fake.api.updateAccount).mockRejectedValueOnce(
      new AccountingApiError(409, 'The account changed or the code is already in use.'),
    )

    await wrapper.get('[data-testid="account-row-1"] [data-testid="account-row-actions"] button').trigger('click')
    await wrapper.get('[data-testid="account-row-1"] [data-testid="edit-account"]').trigger('click')
    await wrapper.get('#account-name').setValue('Operating cash')
    await wrapper.get('[data-testid="account-form"]').trigger('submit')
    await flushPromises()

    const form = wrapper.get('[data-testid="account-form"]')
    expect(form.text()).toContain('This account changed since it was loaded')
    expect(wrapper.text()).not.toContain('Account 1000 updated.')
  })

  it('previews and commits a QuickBooks chart CSV, then refreshes the chart', async () => {
    const fake = makeFake([account(1, '1000', 'Cash')])
    const { wrapper } = await mountView(fake.api, fake.quickBooks)
    const file = new File(['name,type'], 'chart.csv', { type: 'text/csv' })

    await wrapper.get('[data-testid="open-account-import"]').trigger('click')
    await selectFile(wrapper.get('#chart-file'), file)
    await wrapper.get('[data-testid="chart-preview"]').trigger('click')
    await flushPromises()

    expect(fake.quickBooks.uploadChart).toHaveBeenCalledWith('acme', 'preview', file)
    const panel = wrapper.get('[data-testid="chart-import-panel"]')
    expect(panel.text()).toContain('Chart preview')
    expect(panel.text()).toContain('Would create')
    expect(panel.text()).toContain('Row 3:')
    expect(panel.text()).toContain('Unknown subtype "mystery".')
    expect(wrapper.get('[data-testid="chart-preview-table"]').text()).toContain('Chequing')
    expect(fake.api.listAccounts).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="chart-commit"]').trigger('click')
    await flushPromises()

    expect(fake.quickBooks.uploadChart).toHaveBeenLastCalledWith('acme', 'commit', file)
    expect(fake.api.listAccounts).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('Imported 1 account(s).')
    expect(wrapper.text()).toContain('Imported')
  })
})
