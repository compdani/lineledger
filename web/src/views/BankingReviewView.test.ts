// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import { en } from '@/i18n/en'
import type { BankingReviewApi, BankStatementReviewLine } from '@/banking/reviewApi'
import type { BankRulesApi } from '@/banking/bankRulesApi'
import type { BankStatementImportApi } from '@/banking/statementImportApi'
import BankingReviewView from './BankingReviewView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function account(id: number, code: string, name: string, type = 'asset', subtype = 'bank'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function line(overrides: Partial<BankStatementReviewLine> = {}): BankStatementReviewLine {
  return {
    id: 51,
    bank_statement_import_id: 3,
    account_id: 1,
    line_order: 1,
    txn_date: '2026-05-05',
    amount_cents: -2500,
    description: 'Hydro bill',
    fingerprint: 'f-51',
    match_status: 'unmatched',
    balance_cents: null,
    match_confidence: null,
    matched_journal_line_id: null,
    created_journal_entry_id: null,
    import_status: 'committed',
    account_name: 'Chequing',
    account_code: '1000',
    ...overrides,
  }
}

function makeFake() {
  let lines = [line()]
  const list = vi.fn(async () => lines)
  const setExcluded = vi.fn(async (_slug: string, id: number, excluded: boolean) => {
    lines = lines.map((row) => (row.id === id ? { ...row, match_status: excluded ? 'ignored' : 'unmatched' } : row))
  })
  const transferPairs = vi.fn(async () => [
    {
      out_id: 61,
      in_id: 62,
      out_account_id: 1,
      in_account_id: 2,
      out_account_name: '1000 — Chequing',
      in_account_name: '1010 — Savings',
      amount_cents: 5000,
      txn_date: '2026-05-06',
      days_apart: 0,
    },
  ])
  const recordTransfer = vi.fn(async () => undefined)
  const split = vi.fn(async () => undefined)
  const api = { list, setExcluded, transferPairs, recordTransfer, split } as unknown as BankingReviewApi
  const rules = {
    listOptions: vi.fn(async () => ({
      accounts: [
        { id: 10, code: '5000', name: 'Utilities', type: 'expense', subtype: 'expense', active: true },
      ],
      contacts: [{ id: 4, display_name: 'City Power', is_vendor: true, active: true }],
      purchase_tax_codes: [
        { id: 5, code: 'GST', name: 'GST 5%' },
        { id: 6, code: 'HST', name: 'HST 13%' },
      ],
    })),
    createFromStatementLine: vi.fn(async () => ({ id: 1 })),
  } as unknown as BankRulesApi
  const recordLine = vi.fn(async () => ({}))
  const listOpenBills = vi.fn<BankStatementImportApi['listOpenBills']>(async () => [])
  const statement = { recordLine, listOpenBills } as unknown as BankStatementImportApi
  const accounts = {
    listAllAccounts: vi.fn(async () => [
      account(1, '1000', 'Chequing'),
      account(2, '1010', 'Savings'),
    ]),
  }
  return { api, rules, statement, accounts, list, setExcluded, recordLine, listOpenBills, transferPairs, recordTransfer, split }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/banking/review', name: 'banking-review', component: BankingReviewView }],
  })
  await router.push('/acme/banking/review')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BankingReviewView, {
    props: { api: fake.api, rules: fake.rules, statement: fake.statement, accounts: fake.accounts },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return wrapper
}

describe('BankingReviewView', () => {
  it('asks for open bills only where one can be paid, and preselects the suggestion', async () => {
    const fake = makeFake()
    const bill = { id: 7, bill_no: 'MATCH-7', bill_type: 'vendor' as const, due_date: '2026-05-15', open_balance_cents: 2500 }
    fake.list.mockResolvedValue([
      line({ id: 51, suggested_contact_id: 4, suggested_bill_id: 7 }),
      line({ id: 52, suggested_contact_id: 4, amount_cents: 2500 }),
      line({ id: 53, suggested_contact_id: 4, match_status: 'ignored' }),
      line({ id: 54, suggested_contact_id: 4, suggested_bill_allocations: [{ bill_id: 7, amount_cents: 1000 }, { bill_id: 9, amount_cents: 1500 }] }),
      line({ id: 55 }),
    ])
    fake.listOpenBills.mockResolvedValue([bill])
    const wrapper = await mountView(fake)
    expect(fake.listOpenBills.mock.calls.map((call) => call[1])).toEqual([51, 54])
    const picked = (id: number) => (wrapper.get(`[data-testid="review-record-as-${id}"]`).element as HTMLSelectElement).value
    expect(picked(51)).toBe('7')
    expect(picked(54)).toBe('allocations')
    await wrapper.get('[data-testid="add-line-54"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 54, {
      account_id: 0, contact_id: 4, bill_allocations: [{ bill_id: 7, amount_cents: 1000 }, { bill_id: 9, amount_cents: 1500 }],
    })
  })

  it('loads the open bills of a vendor chosen by hand, and ignores an answer that arrives too late', async () => {
    const fake = makeFake()
    const bill = { id: 7, bill_no: 'LATE-7', bill_type: 'vendor' as const, due_date: '2026-05-15', open_balance_cents: 2500 }
    let answer: (bills: (typeof bill)[]) => void = () => undefined
    fake.listOpenBills.mockImplementation(() => new Promise((resolve) => { answer = resolve }))
    const wrapper = await mountView(fake)
    const vendor = wrapper.findAll('select').filter((select) => select.text().includes('City Power')).at(-1)!
    await vendor.setValue('4')
    expect(fake.listOpenBills).toHaveBeenCalledWith('acme', 51, 4)
    const first = answer
    await vendor.findAll('option')[0].setValue()
    first([bill])
    await flushPromises()
    expect(wrapper.find('[data-testid="review-record-as-51"]').exists()).toBe(false)
    await vendor.setValue('4')
    answer([bill])
    await flushPromises()
    expect(wrapper.get('[data-testid="review-record-as-51"]').text()).toContain('LATE-7')
  })

  it('offers exact-balance open bills inline and records the selected bill', async () => {
    const fake = makeFake()
    fake.list.mockResolvedValue([line({ suggested_contact_id: 4 })])
    fake.listOpenBills.mockResolvedValue([
      { id: 7, bill_no: 'MATCH-7', bill_type: 'vendor', due_date: '2026-05-15', open_balance_cents: 2500 },
      { id: 8, bill_no: 'NOT-EXACT', bill_type: 'vendor', due_date: '2026-05-15', open_balance_cents: 2600 },
    ])
    const wrapper = await mountView(fake)
    const recordAs = wrapper.get('[data-testid="review-record-as-51"]')
    expect(recordAs.text()).toContain('Pay bill MATCH-7 (25.00)')
    expect(recordAs.text()).not.toContain('NOT-EXACT')
    expect(fake.listOpenBills).toHaveBeenCalledWith('acme', 51, 4)
    await recordAs.setValue('7')
    await wrapper.get('[data-testid="add-line-51"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 51, { account_id: 0, contact_id: 4, bill_id: 7 })
  })

  it('lists reviewable lines and records the chosen category', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    expect(wrapper.get('[data-testid="review-table"]').text()).toContain('Hydro bill')
    await wrapper.get('[data-testid="review-category-51"]').setValue('10')
    await wrapper.get('[data-testid="add-line-51"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 51, { account_id: 10 })
  })

  it('prefills the row tax pickers from the suggestion and sends both codes', async () => {
    const fake = makeFake()
    fake.api.list = vi.fn(async () => [
      line({
        match_status: 'suggested',
        match_reason: 'Vendor default: HST',
        suggested_tax_code_id: 5,
        suggested_secondary_tax_code_id: 6,
      }),
    ]) as unknown as BankingReviewApi['list']
    const wrapper = await mountView(fake)

    expect((wrapper.get('[data-testid="review-tax-primary-51"]').element as HTMLSelectElement).value).toBe('5')
    expect((wrapper.get('[data-testid="review-tax-secondary-51"]').element as HTMLSelectElement).value).toBe('6')
    expect(wrapper.get('[data-testid="review-reason-51"]').text()).toContain('Vendor default: HST')

    await wrapper.get('[data-testid="review-category-51"]').setValue('10')
    await wrapper.get('[data-testid="add-line-51"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 51, {
      account_id: 10,
      tax_code_id: 5,
      secondary_tax_code_id: 6,
    })
  })

  it('lets an outflow row pick a primary and then a different secondary tax', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    const primary = wrapper.get('[data-testid="review-tax-primary-51"]')
    expect((primary.element as HTMLSelectElement).selectedIndex).toBe(0)

    await primary.setValue('5')
    const secondaryOptions = wrapper.findAll('[data-testid="review-tax-secondary-51"] option')
    expect(secondaryOptions.map((option) => (option.element as HTMLOptionElement).value)).not.toContain('5')
    await wrapper.get('[data-testid="review-tax-secondary-51"]').setValue('6')

    await wrapper.get('[data-testid="review-category-51"]').setValue('10')
    await wrapper.get('[data-testid="add-line-51"]').trigger('click')
    await flushPromises()
    expect(fake.recordLine).toHaveBeenCalledWith('acme', 51, {
      account_id: 10,
      tax_code_id: 5,
      secondary_tax_code_id: 6,
    })
  })

  it('offers no tax picker on an inflow row', async () => {
    const fake = makeFake()
    fake.api.list = vi.fn(async () => [line({ amount_cents: 2500 })]) as unknown as BankingReviewApi['list']
    const wrapper = await mountView(fake)
    expect(wrapper.find('[data-testid="review-tax-primary-51"]').exists()).toBe(false)
  })

  it('sends both split-row tax codes with an outflow split', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    await wrapper.get('[data-testid="split-line-51"]').trigger('click')
    await wrapper.get('[data-testid="review-split-account-0"]').setValue('10')
    await wrapper.get('[data-testid="review-split-tax-0"]').setValue('5')
    await wrapper.get('[data-testid="review-split-secondary-tax-0"]').setValue('6')
    await wrapper.get('[data-testid="review-split-save"]').trigger('click')
    await flushPromises()

    expect(fake.split).toHaveBeenCalledWith('acme', 51, null, [
      { account_id: 10, amount_cents: 2500, tax_code_id: 5, secondary_tax_code_id: 6 },
    ])
  })

  it('excludes a line and restores it from the excluded view', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    await wrapper.get('[data-testid="exclude-line-51"]').trigger('click')
    await flushPromises()
    expect(fake.setExcluded).toHaveBeenCalledWith('acme', 51, true)
    expect(fake.list).toHaveBeenLastCalledWith('acme', { showExcluded: false })
  })

  it('records a suggested inter-account transfer', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    await wrapper.get('[data-testid="record-transfer-61"]').trigger('click')
    await flushPromises()
    expect(fake.recordTransfer).toHaveBeenCalledWith('acme', 61, 62)
  })
})
