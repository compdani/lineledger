// @vitest-environment happy-dom
import { chooseCombo, comboValue } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import type { BankingApi, ChequeDetail, ChequeWritePayload, LeaseCredentials } from '@/banking/api'
import { BankingApiError } from '@/banking/api'
import type { ContactRecord } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { TaxCodeRow } from '@/reference/api'
import ChequesView from './ChequesView.vue'

afterEach(() => {
  vi.clearAllMocks()
  vi.restoreAllMocks()
})

function account(id: number, code: string, name: string, type = 'expense', subtype = 'expense'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: type === 'asset' || type === 'expense' ? 'debit' : 'credit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function contact(id: number, name: string): ContactRecord {
  return {
    id,
    display_name: name,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: true,
    is_vendor: true,
    is_employee: false,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    active: true,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function taxCode(id: number, code: string, rate: string): TaxCodeRow {
  return {
    id,
    record_id: `tc_${id}`,
    code,
    name: `${code} ${rate}%`,
    rate,
    agency_id: 1,
    applies_to: 'both',
    is_recoverable: true,
    is_active: true,
  }
}

function cheque(overrides: Partial<ChequeDetail> = {}): ChequeDetail {
  return {
    id: 8,
    record_id: 'rec_cheque_8',
    cheque_no: 'CHQ-000008',
    cheque_date: '2026-05-02',
    bank_account_id: 1,
    bank_account_name: '1000 - Chequing',
    payee_contact_id: 4,
    payee_name: 'Hydro One',
    amount_cents: 5650,
    status: 'draft',
    memo: 'Utilities',
    updated: '2026-05-02 00:00:00.000Z',
    lines: [
      {
        id: 11,
        account_id: 7,
        description: 'May power',
        amount_cents: 5000,
        tax_code_id: 7,
        tax_cents: 650,
        secondary_tax_cents: 0,
      },
    ],
    ...overrides,
  }
}

function fakeLocks(): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({ acquired: true, token: 'tok', version: '7', noun: 'cheque' })),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '7' })),
    release: vi.fn(async () => undefined),
  }
}

function makeFake(detail = cheque()) {
  const listCheques = vi.fn(async () => ({
    items: [
      { ...detail, id: 8, status: 'draft' },
      { ...detail, id: 9, record_id: 'rec_cheque_9', cheque_no: 'CHQ-000009', status: 'posted', amount_cents: 10000 },
    ],
  }))
  const getCheque = vi.fn(async (_slug: string, id: number) => ({ ...detail, id }))
  const createCheque = vi.fn(async (_slug: string, payload: ChequeWritePayload) => ({
    ...detail,
    id: 99,
    cheque_no: payload.cheque_no,
  }))
  const updateCheque = vi.fn(async (_slug: string, id: number, payload: ChequeWritePayload, _lease?: LeaseCredentials) => ({
    ...detail,
    id,
    cheque_no: payload.cheque_no,
  }))
  const runChequeAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...detail,
    id,
    status: action === 'post' ? 'posted' : 'voided',
  }))
  const getChequeNumber = vi.fn(async (_slug: string, _bank: number, number: string, _chequeId?: number, suggest?: boolean) => ({
    next_cheque_no: suggest ? '1001' : '',
    duplicate: !suggest && (number === '1002' || number === '1003'),
  }))
  const api = {
    listCheques,
    getCheque,
    getChequeNumber,
    createCheque,
    updateCheque,
    deleteCheque: vi.fn(async () => undefined),
    runChequeAction,
    listDeposits: vi.fn(),
    getDeposit: vi.fn(),
    createDeposit: vi.fn(),
    updateDeposit: vi.fn(),
    deleteDeposit: vi.fn(),
    runDepositAction: vi.fn(),
    listDepositReceipts: vi.fn(),
    listUndepositedSalesReceipts: vi.fn(),
  } as unknown as BankingApi
  const accounts = {
    listAllAccounts: vi.fn(async () => [
      account(1, '1000', 'Chequing', 'asset', 'bank'),
      account(4, '4000', 'Sales', 'income', 'income'),
      account(7, '6000', 'Utilities', 'expense', 'expense'),
      account(8, '2000', 'Accounts Payable', 'liability', 'accounts_payable'),
    ]),
  }
  const contacts = {
    listContacts: vi.fn(async () => ({ items: [contact(4, 'Hydro One')], next_after: null })),
  }
  const taxCodesApi = {
    get: vi.fn(async (_slug: string, kind: string) => {
      if (kind === 'tax-codes') {
        return { kind: 'tax-codes' as const, items: [taxCode(7, 'GST', '5')] }
      }
      return { kind: kind as never, items: [] }
    }),
  }
  return { api, accounts, contacts, taxCodesApi, listCheques, getCheque, getChequeNumber, createCheque, updateCheque, runChequeAction }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/cheques', locks?: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/cheques', name: 'cheques', component: ChequesView },
      { path: '/:company/cheques/create', name: 'cheques-create', component: ChequesView },
      { path: '/:company/cheques/:id', name: 'cheques-show', component: ChequesView },
      { path: '/:company/cheques/:id/edit', name: 'cheques-edit', component: ChequesView },
      { path: '/:company/banking', name: 'banking', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ChequesView, {
    props: {
      api: fake.api,
      accounts: fake.accounts,
      contacts: fake.contacts as never,
      taxCodesApi: fake.taxCodesApi as never,
      ...(locks ? { locks } : {}),
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('ChequesView', () => {
  it('lists cheques with payee, bank, amount, and status', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const table = wrapper.get('[data-testid="cheque-table"]').text()
    expect(table).toContain('CHQ-000008')
    expect(table).toContain('Hydro One')
    expect(table).toContain('1000 - Chequing')
    expect(table).toContain('56.50')
    expect(wrapper.get('[data-testid="cheque-status-8"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="cheque-status-9"]').text()).toBe('Posted')
  })

  it('creates a new payee and a new line vendor in the same save', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/cheques/create')

    await wrapper.get('[data-testid="cheque-number"]').setValue('1002')
    await wrapper.get('[data-testid="cheque-payee-name"]').setValue('')
    await wrapper.get('[data-testid="cheque-payee"]').setValue('Quick Payee')
    await wrapper.get('[data-testid="cheque-new-payee-start"]').trigger('click')
    await chooseCombo(wrapper.get('[data-testid="cheque-line-account"]'), 8)
    await wrapper.get('[data-testid="cheque-line-contact"]').setValue('Line Vendor')
    await wrapper.get('[data-testid="cheque-line-new-contact-start"]').trigger('click')
    await wrapper.get('[data-testid="cheque-line-description"]').setValue('Bill')
    await wrapper.get('[data-testid="cheque-line-amount"]').setValue('10.00')
    await flushPromises()

    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createCheque).toHaveBeenCalledWith('acme', expect.objectContaining({
      new_payee_name: 'Quick Payee',
      lines: [expect.objectContaining({ new_contact_name: 'Line Vendor' })],
    }))
  })

  it('suggests the next cheque number and warns about a used one without blocking', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/cheques/create')

    expect((wrapper.get('[data-testid="cheque-number"]').element as HTMLInputElement).value).toBe('1001')
    expect(fake.getChequeNumber).toHaveBeenCalledWith('acme', 1, '', undefined, true)

    await wrapper.get('[data-testid="cheque-number"]').setValue('1002')
    await wrapper.get('[data-testid="cheque-number"]').trigger('blur')
    await flushPromises()
    expect(wrapper.get('[data-testid="duplicate-cheque-warning"]').text()).toContain('Already used')

    await wrapper.get('[data-testid="cheque-number"]').setValue('1004')
    await wrapper.get('[data-testid="cheque-number"]').trigger('blur')
    await flushPromises()
    expect(wrapper.find('[data-testid="duplicate-cheque-warning"]').exists()).toBe(false)
  })

  it('duplicates a cheque into a fresh draft with the source bank, payee, memo and lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/cheques/create?from=9')

    expect(fake.getCheque).toHaveBeenCalledWith('acme', 9)
    expect((wrapper.get('[data-testid="cheque-number"]').element as HTMLInputElement).value).toBe('1001')
    expect((wrapper.get('[data-testid="cheque-bank"]').element as HTMLSelectElement).value).toBe('1')
    expect((wrapper.get('[data-testid="cheque-payee-name"]').element as HTMLInputElement).value).toBe('Hydro One')
    expect((wrapper.get('[data-testid="cheque-memo"]').element as HTMLInputElement).value).toBe('Utilities')
  })

  it('takes the payee as the vendor of a payables line', async () => {
    const fake = makeFake()
    fake.accounts.listAllAccounts.mockResolvedValue([
      account(1, '1000', 'Chequing', 'asset', 'bank'),
      account(8, '2000', 'Accounts Payable', 'liability', 'accounts_payable'),
    ])
    const { wrapper } = await mountView(fake, '/acme/cheques/create')
    await chooseCombo(wrapper.get('[data-testid="cheque-payee"]'), 4)
    await flushPromises()
    await chooseCombo(wrapper.get('[data-testid="cheque-line-account"]'), 8)
    expect(comboValue(wrapper.get('[data-testid="cheque-line-contact"]'))).toBe('4')
  })

  it('uses a purchase account default, preserves a chosen tax, and clears tax on AP', async () => {
    const fake = makeFake()
    fake.accounts.listAllAccounts.mockResolvedValue([
      account(1, '1000', 'Chequing', 'asset', 'bank'),
      { ...account(4, '4000', 'Sales', 'income', 'income'), default_tax_code_id: 8 },
      { ...account(7, '6000', 'Utilities'), default_tax_code_id: 7 },
      { ...account(9, '6100', 'Supplies'), default_tax_code_id: 9 },
      account(8, '2000', 'Accounts Payable', 'liability', 'accounts_payable'),
    ])
    fake.taxCodesApi.get.mockImplementation(async (_slug, kind) => ({
      kind: kind as 'tax-codes',
      items: kind === 'tax-codes' ? [
        taxCode(7, 'GST', '5'), { ...taxCode(8, 'Sale', '7'), applies_to: 'sale_only' }, taxCode(9, 'Second', '9'),
      ] : [],
    }))
    const { wrapper } = await mountView(fake, '/acme/cheques/create')
    const accountSelect = wrapper.get('[data-testid="cheque-line-account"]')
    const tax = wrapper.get<HTMLSelectElement>('[data-testid="cheque-line-tax"]')
    await chooseCombo(accountSelect, 4)
    expect(tax.element.value).toBe('No tax')
    await chooseCombo(accountSelect, 7)
    expect(tax.element.value).toBe('7')
    await chooseCombo(accountSelect, 9)
    expect(tax.element.value).toBe('7')
    await chooseCombo(accountSelect, 8)
    await chooseCombo(accountSelect, 9)
    expect(tax.element.value).toBe('9')
  })

  it('folds the mailing address, lets the user edit it, and keeps the summary current', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/cheques/create')
    const toggle = wrapper.get('[data-testid="cheque-address-toggle"]')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="cheque-address-summary"]').text()).toBe('No address')
    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get<HTMLElement>('#cheque-payee-address').element.style.display).not.toBe('none')
    await wrapper.get('[data-testid="cheque-payee-line1"]').setValue('15 First Street')
    await toggle.trigger('click')
    expect(wrapper.get<HTMLElement>('#cheque-payee-address').element.style.display).toBe('none')
    expect(wrapper.get('[data-testid="cheque-address-summary"]').text()).toBe('15 First Street')
  })

  it('creates a cheque with tax and computed total', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/cheques/create')

    await wrapper.get('[data-testid="cheque-number"]').setValue('1001')
    await wrapper.get('[data-testid="cheque-payee-name"]').setValue('Hydro One')
    await chooseCombo(wrapper.get('[data-testid="cheque-line-account"]'), 7)
    await wrapper.get('[data-testid="cheque-line-description"]').setValue('May power')
    await wrapper.get('[data-testid="cheque-line-amount"]').setValue('100.00')
    await wrapper.get('[data-testid="cheque-line-tax"]').setValue('7')
    await flushPromises()
    expect(wrapper.get('[data-testid="cheque-total"]').text()).toBe('105.00')

    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createCheque).toHaveBeenCalledWith('acme', {
      bank_account_id: 1,
      cheque_no: '1001',
      cheque_date: todayDateString(),
      payee_name: 'Hydro One',
      payee_address: { line1: '', line2: '', city: '', region: '', postal_code: '', country: '' },
      memo: '',
      lines: [
        {
          account_id: 7,
          description: 'May power',
          amount_cents: 10000,
          tax_code_id: 7,
        },
      ],
    })
  })

  it('edits with a lease and sends the lease headers', async () => {
    const fake = makeFake()
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/cheques/8/edit', locks)
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'cheques', 'rec_cheque_8', false)
    await wrapper.get('[data-testid="cheque-line-amount"]').setValue('123.45')
    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateCheque).toHaveBeenCalledTimes(1)
    const [, id, payload, lease] = fake.updateCheque.mock.calls[0]
    expect(id).toBe(8)
    expect(payload.lines[0].amount_cents).toBe(12345)
    expect(lease).toEqual({ token: 'tok', version: '7' })
  })

  it('posts a draft from the show page under a lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/cheques/8', locks)
    await flushPromises()

    await wrapper.get('[data-testid="cheque-post"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.runChequeAction).toHaveBeenCalledWith('acme', 8, 'post', { token: 'tok', version: '7' })
    expect(wrapper.get('[data-testid="cheque-show-status"]').text()).toBe('Posted')
  })

  it('shows server validation errors instead of hiding them', async () => {
    const fake = makeFake()
    fake.createCheque.mockRejectedValueOnce(
      new BankingApiError(422, 'The cheque no has already been taken.', {
        message: 'The given data was invalid.',
        errors: { cheque_no: ['The cheque no has already been taken.'] },
      }),
    )
    const { wrapper } = await mountView(fake, '/acme/cheques/create')

    await wrapper.get('[data-testid="cheque-number"]').setValue('1001')
    await wrapper.get('[data-testid="cheque-payee-name"]').setValue('Hydro One')
    await chooseCombo(wrapper.get('[data-testid="cheque-line-account"]'), 7)
    await wrapper.get('[data-testid="cheque-line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('The cheque no has already been taken.')
  })

  it('deletes a draft from the show page only when confirmed', async () => {
    const fake = makeFake()
    const remove = vi.mocked((fake.api as unknown as { deleteCheque: ReturnType<typeof vi.fn> }).deleteCheque)
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    const { wrapper } = await mountView(fake, '/acme/cheques/8', fakeLocks())
    await flushPromises()
    const trigger = async () => {
      if (!wrapper.find('[data-testid="cheque-delete"]').exists()) await wrapper.get('[data-testid="cheque-actions-menu"] button').trigger('click')
      await wrapper.get('[data-testid="cheque-delete"]').trigger('click')
      await flushPromises()
      await flushPromises()
    }
    await trigger()
    expect(remove).not.toHaveBeenCalled()
    confirm.mockReturnValue(true)
    await trigger()
    expect(remove).toHaveBeenCalledExactlyOnceWith('acme', 8, { token: 'tok', version: '7' })
  })

  it('voids a posted check from the show page only when confirmed', async () => {
    const fake = makeFake(cheque({ status: 'posted' }))
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    const { wrapper } = await mountView(fake, '/acme/cheques/8', fakeLocks())
    await flushPromises()
    const trigger = async () => {
      if (!wrapper.find('[data-testid="cheque-void"]').exists()) await wrapper.get('[data-testid="cheque-actions-menu"] button').trigger('click')
      await wrapper.get('[data-testid="cheque-void"]').trigger('click')
      await flushPromises()
      await flushPromises()
    }
    await trigger()
    expect(fake.runChequeAction).not.toHaveBeenCalled()
    confirm.mockReturnValue(true)
    await trigger()
    expect(fake.runChequeAction).toHaveBeenCalledExactlyOnceWith('acme', 8, 'void', { token: 'tok', version: '7' })
  })
})
