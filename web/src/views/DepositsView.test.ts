// @vitest-environment happy-dom
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { type AccountSummary } from '@/accounting/api'
import { BankingApiError, type BankingApi, type DepositDetail, type DepositWritePayload, type LeaseCredentials } from '@/banking/api'
import type { ContactRecord } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import DepositsView from './DepositsView.vue'

afterEach(() => {
  vi.clearAllMocks()
  vi.restoreAllMocks()
})

function account(id: number, code: string, name: string, type = 'asset', subtype = 'bank'): AccountSummary {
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
    is_vendor: false,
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

function deposit(overrides: Partial<DepositDetail> = {}): DepositDetail {
  return {
    id: 3,
    record_id: 'rec_deposit_3',
    deposit_no: 'DEP-000003',
    deposit_date: '2026-05-05',
    bank_account_id: 1,
    bank_account_name: '1000 - Chequing',
    amount_cents: 12500,
    status: 'draft',
    memo: 'May bank run',
    updated: '2026-05-05 00:00:00.000Z',
    lines: [
      {
        id: 31,
        sales_receipt_id: 21,
        sales_receipt_no: 'SR-000021',
        description: 'Sales receipt SR-000021',
        amount_cents: 12500,
      },
    ],
    ...overrides,
  }
}

function fakeLocks(): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({ acquired: true, token: 'tok', version: '9', noun: 'deposit' })),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '9' })),
    release: vi.fn(async () => undefined),
  }
}

function makeFake(detail = deposit()) {
  const listDeposits = vi.fn(async () => ({
    items: [
      { ...detail, id: 3, status: 'draft' },
      { ...detail, id: 4, record_id: 'rec_deposit_4', deposit_no: 'DEP-000004', status: 'posted', amount_cents: 9000 },
    ],
  }))
  const getDeposit = vi.fn(async (_slug: string, id: number) => ({ ...detail, id }))
  const createDeposit = vi.fn(async (_slug: string, payload: DepositWritePayload) => ({
    ...detail,
    id: 99,
    deposit_no: payload.deposit_no ?? 'DEP-000099',
    amount_cents: 12500,
  }))
  const updateDeposit = vi.fn(async (_slug: string, id: number, _payload: DepositWritePayload, _lease?: LeaseCredentials) => ({
    ...detail,
    id,
  }))
  const runDepositAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...detail,
    id,
    status: action === 'post' ? 'posted' : 'voided',
  }))
  const listDepositReceipts = vi.fn(async () => ({
    today: '2026-05-04',
    company_currency_code: 'USD',
    items: [
      {
        id: 21,
        source: 'sales',
        receipt_no: 'SR-000021',
        reference: '',
        included: false,
        receipt_date: '2026-05-04',
        contact_name: 'Acme Corp',
        payment_method: 'Cash',
        amount_cents: 12500,
      },
      {
        id: 22,
        source: 'customer',
        receipt_no: 'REC-000022',
        receipt_date: '2026-05-04',
        contact_name: 'Acme Corp',
        payment_method: 'Check',
        amount_cents: 50000,
        reference: 'CHK-6',
        included: false,
      },
      {
        id: 23,
        source: 'customer',
        receipt_no: 'REC-000023',
        receipt_date: '2026-05-04',
        contact_name: 'Acme Corp',
        payment_method: 'Visa',
        amount_cents: -500,
        reference: 'REFUND-1',
        included: false,
      },
    ],
  }))
  const api = {
    listDeposits,
    getDeposit,
    createDeposit,
    updateDeposit,
    deleteDeposit: vi.fn(async () => undefined),
    runDepositAction,
    listDepositReceipts,
    listCheques: vi.fn(),
    getCheque: vi.fn(),
    createCheque: vi.fn(),
    updateCheque: vi.fn(),
    deleteCheque: vi.fn(),
    runChequeAction: vi.fn(),
  } as unknown as BankingApi
  const accounts = {
    listAllAccounts: vi.fn(async () => [
      account(1, '1000', 'Chequing', 'asset', 'bank'),
      account(4, '1200', 'Undeposited Funds', 'asset', 'undeposited_funds'),
      account(7, '6000', 'Utilities', 'expense', 'expense'),
    ]),
  }
  const contacts = {
    listContacts: vi.fn(async () => ({ items: [contact(4, 'Acme Corp')], next_after: null })),
  }
  const lists = {
    get: vi.fn(async (_slug: string, kind: string) => ({ kind: kind as never, items: [] })),
  }
  return { api, accounts, contacts, lists, listDeposits, getDeposit, createDeposit, updateDeposit, runDepositAction, listDepositReceipts }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/deposits', locks?: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/deposits', name: 'deposits', component: DepositsView },
      { path: '/:company/deposits/create', name: 'deposits-create', component: DepositsView },
      { path: '/:company/deposits/:id', name: 'deposits-show', component: DepositsView },
      { path: '/:company/deposits/:id/edit', name: 'deposits-edit', component: DepositsView },
      { path: '/:company/banking', name: 'banking', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(DepositsView, {
    props: {
      api: fake.api,
      accounts: fake.accounts,
      contacts: fake.contacts as never,
      lists: fake.lists as never,
      ...(locks ? { locks } : {}),
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('DepositsView', () => {
  it('saves the account chosen in the other-deposit line picker', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/create')
    await wrapper.get('[data-testid="deposit-add-line"]').trigger('click')
    await chooseCombo(wrapper.get('[data-testid="deposit-line-account"]'), 7)
    await wrapper.get('[data-testid="deposit-line-description"]').setValue('Utility rebate')
    await wrapper.get('[data-testid="deposit-line-amount"]').setValue('42.15')
    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createDeposit).toHaveBeenCalledWith('acme', expect.objectContaining({
      lines: [expect.objectContaining({ account_id: 7, description: 'Utility rebate', amount_cents: 4215 })],
    }))
  })

  it('lists deposits with bank, amount, and status', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const table = wrapper.get('[data-testid="deposit-table"]').text()
    expect(table).toContain('DEP-000003')
    expect(table).toContain('1000 - Chequing')
    expect(table).toContain('125.00')
    expect(wrapper.get('[data-testid="deposit-status-3"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="deposit-status-4"]').text()).toBe('Posted')
  })

  it('creates a deposit from selected undeposited receipts', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/create')

    await wrapper.get('[data-testid="deposit-receipt-21"] input[type="checkbox"]').setValue(true)
    await flushPromises()
    expect(wrapper.get('[data-testid="deposit-total"]').text()).toBe('125.00')

    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createDeposit).toHaveBeenCalledWith('acme', {
      bank_account_id: 1,
      deposit_date: '2026-05-04',
      memo: '',
      lines: [{ sales_receipt_id: 21 }],
    })
  })

  it('sends a selected customer receipt through the deposit form', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/create')
    const row = wrapper.get('[data-testid="deposit-receipt-22"]')
    expect(row.text()).toContain('CHK-6')
    await row.get('input').setValue(true)
    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createDeposit).toHaveBeenCalledWith('acme', expect.objectContaining({ lines: [{ customer_receipt_id: 22 }] }))
  })

  it('exports both receipt sources in the displayed order with their tick state', async () => {
    const fake = makeFake()
    const exportDepositReceipts = vi.fn(async () => { throw new Error('Download test') })
    fake.api.exportDepositReceipts = exportDepositReceipts
    const { wrapper } = await mountView(fake, '/acme/deposits/create')
    const table = wrapper.get('[data-testid="deposit-receipts"]')
    const order = () => table.findAll('tbody tr').map((row) => row.attributes('data-testid'))
    const clickHeader = (label: string) => table.findAll('thead button').find((button) => button.text().startsWith(label))!.trigger('click')
    await table.get('[data-testid="deposit-receipt-21"] input').setValue(true)
    await clickHeader('Amount')
    expect(order()).toEqual(['deposit-receipt-23', 'deposit-receipt-21', 'deposit-receipt-22'])
    await clickHeader('Amount')
    expect(order()).toEqual(['deposit-receipt-22', 'deposit-receipt-21', 'deposit-receipt-23'])
    await clickHeader('Ref')
    expect(order()).toEqual(['deposit-receipt-21', 'deposit-receipt-22', 'deposit-receipt-23'])
    expect(table.get('[data-testid="deposit-receipt-22"]').text()).toContain('CHK-6')
    await wrapper.findAll('details button').find((button) => button.text() === 'CSV')!.trigger('click')
    expect(exportDepositReceipts).toHaveBeenCalledWith('acme', 'csv', expect.objectContaining({
      date: '2026-05-04',
      rows: [
        { source: 'sales', id: 21, selected: true },
        { source: 'customer', id: 22, selected: false },
        { source: 'customer', id: 23, selected: false },
      ],
    }))
  })

  it('allows a refund receipt to make the deposit total negative like Laravel', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/create')
    const row = wrapper.get('[data-testid="deposit-receipt-23"]')
    expect(row.text()).toContain('REFUND-1')
    await row.get('input').setValue(true)
    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createDeposit).toHaveBeenCalledWith('acme', expect.objectContaining({
      deposit_date: '2026-05-04',
      lines: [{ customer_receipt_id: 23 }],
    }))
  })

  it('duplicates only manual lines, with a fresh date and number', async () => {
    const fake = makeFake(deposit({
      status: 'posted',
      lines: [
        { id: 31, customer_receipt_id: 22, description: 'Receipt', amount_cents: 50000 },
        { id: 32, account_id: 7, description: 'Other income', amount_cents: 500 },
      ],
    }))
    const { wrapper, router } = await mountView(fake, '/acme/deposits/3')
    const duplicate = wrapper.get('[data-testid="deposit-duplicate"]')
    await router.push(duplicate.attributes('href')!)
    await flushPromises()
    expect((wrapper.get('[data-testid="deposit-number"]').element as HTMLInputElement).value).toBe('')
    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createDeposit).toHaveBeenCalledWith('acme', {
      bank_account_id: 1,
      deposit_date: '2026-05-04',
      memo: 'May bank run',
      lines: [{ account_id: 7, description: 'Other income', amount_cents: 500 }],
    })
  })

  it('edits with a lease and sends the lease headers', async () => {
    const fake = makeFake(deposit({
      lines: [
        {
          id: 31,
          sales_receipt_id: 21,
          sales_receipt_no: 'SR-000021',
          description: 'Sales receipt SR-000021',
          amount_cents: 12500,
        },
        {
          id: 32,
          account_id: 7,
          description: 'Bank fee',
          amount_cents: -500,
        },
      ],
      amount_cents: 12000,
    }))
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/deposits/3/edit', locks)
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'deposits', 'rec_deposit_3', false)
    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateDeposit).toHaveBeenCalledTimes(1)
    const [, id, payload, lease] = fake.updateDeposit.mock.calls[0]
    expect(id).toBe(3)
    expect(payload.lines).toEqual([
      { sales_receipt_id: 21 },
      { account_id: 7, description: 'Bank fee', amount_cents: -500 },
    ])
    expect(lease).toEqual({ token: 'tok', version: '9' })
  })

  it('voids a posted deposit from the show page under a lease', async () => {
    const fake = makeFake(deposit({ status: 'posted', amount_cents: 12500 }))
    const locks = fakeLocks()
    vi.stubGlobal('confirm', vi.fn(() => true))
    const { wrapper } = await mountView(fake, '/acme/deposits/3', locks)
    await flushPromises()

    await wrapper.get('[data-testid="deposit-void"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.runDepositAction).toHaveBeenCalledWith('acme', 3, 'void', { token: 'tok', version: '9' })
    expect(wrapper.get('[data-testid="deposit-show-status"]').text()).toBe('Void')
  })

  it('shows server validation errors on a rejected save', async () => {
    const fake = makeFake()
    fake.updateDeposit.mockRejectedValueOnce(
      new BankingApiError(422, 'The deposit no has already been taken.', {
        message: 'The given data was invalid.',
        errors: { deposit_no: ['The deposit no has already been taken.'] },
      }),
    )
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/deposits/3/edit', locks)
    await flushPromises()

    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('The deposit no has already been taken.')
  })
  it('ticks every receipt, and for a foreign bank only clears them', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/create')
    const all = () => wrapper.get<HTMLInputElement>('[data-testid="deposit-receipts"] thead input')
    const ticked = () => wrapper.findAll<HTMLInputElement>('[data-testid="deposit-receipts"] tbody input').map((box) => box.element.checked)
    await all().trigger('change')
    expect(ticked()).toEqual([true, true, true])
    await all().trigger('change')
    expect(ticked()).toEqual([false, false, false])

    const foreign = makeFake()
    foreign.accounts.listAllAccounts.mockResolvedValue([account(1, '1000', 'Home bank'), { ...account(2, '1010', 'Euro bank'), currency_code: 'EUR' } as never])
    const second = (await mountView(foreign, '/acme/deposits/create')).wrapper
    const box = () => second.get<HTMLInputElement>('[data-testid="deposit-receipts"] thead input')
    const bank = second.get('[data-testid="deposit-bank"]')
    await bank.setValue('1')
    await box().trigger('change')
    await bank.setValue('2')
    expect(box().element.disabled).toBe(false)
    await box().trigger('change')
    expect(box().element.disabled).toBe(true)
  })

  it('exports a saved draft with its bank, shows a refusal, and resets the order for another deposit', async () => {
    const fake = makeFake()
    const exportDepositReceipts = vi.fn(async () => { throw new BankingApiError(400, 'Reload the picker.') })
    fake.api.exportDepositReceipts = exportDepositReceipts
    const { wrapper, router } = await mountView(fake, '/acme/deposits/3/edit', fakeLocks())
    const header = (label: string) => wrapper.findAll('[data-testid="deposit-receipts"] thead button').find((button) => button.text().startsWith(label))!
    const order = () => wrapper.findAll('[data-testid="deposit-receipts"] tbody tr').map((row) => row.attributes('data-testid'))
    await header('Amount').trigger('click')
    await header('Amount').trigger('click')
    expect(order()[0]).toBe('deposit-receipt-22')
    await wrapper.findAll('details button').find((button) => button.text() === 'PDF')!.trigger('click')
    await flushPromises()
    expect(exportDepositReceipts).toHaveBeenCalledWith('acme', 'pdf', expect.objectContaining({ deposit_id: 3, bank_account_id: 1 }))
    expect(wrapper.text()).toContain('Reload the picker.')
    await router.push('/acme/deposits/create')
    await flushPromises()
    await flushPromises()
    expect(order()).toEqual(['deposit-receipt-21', 'deposit-receipt-22', 'deposit-receipt-23'])
    expect(header('Date').text()).toContain('↑')
  })

  it('deletes a draft from the show page only when confirmed', async () => {
    const fake = makeFake()
    const remove = vi.mocked((fake.api as unknown as { deleteDeposit: ReturnType<typeof vi.fn> }).deleteDeposit)
    const confirm = vi.fn(() => false)
    vi.stubGlobal('confirm', confirm)
    const { wrapper } = await mountView(fake, '/acme/deposits/3', fakeLocks())
    await flushPromises()
    const trigger = async () => {
      if (!wrapper.find('[data-testid="deposit-delete"]').exists()) await wrapper.get('[data-testid="row-actions"]').trigger('click')
      await wrapper.get('[data-testid="deposit-delete"]').trigger('click')
      await flushPromises()
      await flushPromises()
    }
    await trigger()
    expect(remove).not.toHaveBeenCalled()
    confirm.mockReturnValue(true)
    await trigger()
    expect(remove).toHaveBeenCalledExactlyOnceWith('acme', 3, { token: 'tok', version: '9' })
  })

  it('posts a draft from the show page under a lease', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/deposits/3', fakeLocks())
    await flushPromises()
    await wrapper.get('[data-testid="deposit-post"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.runDepositAction).toHaveBeenCalledExactlyOnceWith('acme', 3, 'post', { token: 'tok', version: '9' })
  })
})
