// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { ReportsApi, TransferSummary } from '@/reports/api'
import TransfersView from './TransfersView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function account(id: number, code: string, name: string, overrides: Partial<AccountSummary> = {}): AccountSummary {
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
    updated: '2026-01-01 00:00:00.000Z',
    ...overrides,
  }
}

function transfer(overrides: Partial<TransferSummary> = {}): TransferSummary {
  return {
    id: 1,
    record_id: 'rec-transfer-1',
    transfer_no: 'XFR-000001',
    from_account_id: 1,
    to_account_id: 2,
    transfer_date: '2026-05-01',
    memo: '',
    from_amount_cents: 2500,
    to_amount_cents: 2500,
    status: 'draft',
    updated: '2026-05-01 00:00:00.000Z',
    ...overrides,
  }
}

function makeFake() {
  const listTransfers = vi.fn(async () => ({ items: [transfer()] }))
  const createTransfer = vi.fn(async () => transfer({ id: 2, transfer_no: 'XFR-000002' }))
  const updateTransfer = vi.fn(async () => transfer({ memo: 'Move' }))
  const runTransferAction = vi.fn(async () => transfer({ status: 'posted' }))
  const deleteTransfer = vi.fn(async () => undefined)
  const acquire = vi.fn(async () => ({
    acquired: true,
    enabled: true,
    token: 'lease',
    version: '1',
    noun: 'transfer',
  }))
  const getTransfer = vi.fn(async () => transfer())
  const api = {
    listTransfers,
    getTransfer,
    createTransfer,
    updateTransfer,
    runTransferAction,
    deleteTransfer,
  } as unknown as ReportsApi
  const locks = {
    acquire,
    heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })),
    release: vi.fn(async () => undefined),
  } as unknown as EditLocksApi
  return { api, locks, listTransfers, getTransfer, createTransfer, updateTransfer, runTransferAction, acquire }
}

async function mountView(fake: ReturnType<typeof makeFake>, accountRows?: AccountSummary[], path = '/acme/transfers') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/transfers', name: 'banking-transfers', component: TransfersView },
      { path: '/:company/transfers/:id', name: 'banking-transfers-show', component: TransfersView },
      { path: '/:company/accounting/journal-entries/:id', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(TransfersView, {
    props: {
      api: fake.api,
      locks: fake.locks,
      accounts: {
        listAllAccounts: async () => accountRows ?? [account(1, '1000', 'Chequing'), account(2, '1010', 'Savings')],
      },
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

describe('TransfersView', () => {
  it('renders recorded account labels and currencies in the list and detail', async () => {
    const fake = makeFake()
    const row = transfer({
      from_account_id: 13,
      to_account_id: 14,
      from_account_label: '2000 — Former bank',
      to_account_label: '2100 — CAD card',
      from_amount_cents: 50000,
      to_amount_cents: 69000,
      from_currency_code: 'USD',
      to_currency_code: 'CAD',
      home_currency_code: 'USD',
      home_amount_cents: 50000,
      has_home_amount_cents: true,
      journal_entry_id: 70,
    })
    fake.listTransfers.mockResolvedValue({ items: [row] })
    fake.getTransfer.mockResolvedValue(row)
    const index = await mountView(fake, [])
    const detail = await mountView(fake, [], '/acme/transfers/1')
    for (const text of [index.get('[data-testid="transfer-table"]').text(), detail.get('[data-testid="transfer-detail"]').text()]) {
      expect(text).toContain('2000 — Former bank')
      expect(text).toContain('2100 — CAD card')
      expect(text).toContain('500.00 USD')
      expect(text).toContain('690.00 CAD')
    }
    const shell = detail.get('[data-testid="transfer-detail"]')
    expect(shell.text()).toContain('Home value500.00 USD')
    expect(shell.get('a').attributes('href')).toBe('/acme/accounting/journal-entries/70')
    // Both sides in one currency need no separate home value.
    fake.getTransfer.mockResolvedValue({ ...row, to_currency_code: 'USD' })
    const same = await mountView(fake, [], '/acme/transfers/1')
    expect(same.get('[data-testid="transfer-detail"]').text()).not.toContain('Home value')
  })

  it('creates a transfer and posts a draft under an edit lease', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)

    await wrapper.get('[data-testid="new-transfer"]').trigger('click')
    await wrapper.get('[data-testid="transfer-from"]').setValue('1')
    await wrapper.get('[data-testid="transfer-to"]').setValue('2')
    await wrapper.get('[data-testid="transfer-amount"]').setValue('25.00')
    await wrapper.get('[data-testid="transfer-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createTransfer).toHaveBeenCalledWith('acme', expect.objectContaining({
      from_account_id: 1,
      to_account_id: 2,
      from_amount_cents: 2500,
      to_amount_cents: 2500,
    }))

    await wrapper.get('[data-testid="post-transfer-1"]').trigger('click')
    await flushPromises()
    expect(fake.acquire).toHaveBeenCalledWith('acme', 'transfers', 'rec-transfer-1', false)
    expect(fake.runTransferAction).toHaveBeenCalledWith('acme', 1, 'post', { token: 'lease', version: '1' })
  })

  it('offers opted-in liability accounts and never AR or AP', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake, [
      account(1, '1000', 'Chequing'),
      account(3, '2400', 'Shareholder Loan', {
        type: 'liability', subtype: 'current_liability', normal_balance: 'credit', use_in_transfers: true,
      }),
      account(4, '2000', 'Accounts payable', {
        type: 'liability', subtype: 'accounts_payable', normal_balance: 'credit', use_in_transfers: true,
      }),
    ])

    await wrapper.get('[data-testid="new-transfer"]').trigger('click')
    const options = wrapper.get('[data-testid="transfer-to"]').findAll('option').map((option) => option.text())
    expect(options.some((text) => text.includes('Shareholder Loan'))).toBe(true)
    expect(options.some((text) => text.includes('Accounts payable'))).toBe(false)
  })

  it('takes an edit lease before changing a draft', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    await wrapper.get('[data-testid="edit-transfer-1"]').trigger('click')
    await flushPromises()
    expect(fake.acquire).toHaveBeenCalledWith('acme', 'transfers', 'rec-transfer-1', false)
    expect(wrapper.find('[data-testid="transfer-form"]').exists()).toBe(true)
  })

  it('edits, posts and voids from the detail page under a lease', async () => {
    const press = async (status: string, label: string) => {
      const fake = makeFake()
      fake.getTransfer.mockResolvedValue(transfer({ status }))
      const wrapper = await mountView(fake, undefined, '/acme/transfers/1')
      const button = wrapper.get('[data-testid="transfer-detail"]').findAll('button').find((node) => node.text() === label)
      expect(button, label).toBeDefined()
      await button!.trigger('click')
      await flushPromises()
      expect(fake.acquire).toHaveBeenCalledWith('acme', 'transfers', 'rec-transfer-1', false)
      return { fake, wrapper }
    }
    const { fake: posted } = await press('draft', en.transfersPost)
    expect(posted.runTransferAction).toHaveBeenCalledExactlyOnceWith('acme', 1, 'post', { token: 'lease', version: '1' })
    const { fake: voided } = await press('posted', en.transfersVoid)
    expect(voided.runTransferAction).toHaveBeenCalledExactlyOnceWith('acme', 1, 'void', { token: 'lease', version: '1' })
    const { wrapper: editing } = await press('draft', en.transfersEdit)
    expect(editing.find('[data-testid="transfer-form"]').exists()).toBe(true)
  })
})
