// @vitest-environment happy-dom
import { selectCombo } from '@/components/ui/comboTestSupport'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it, vi } from 'vitest'
import type { SalesReceipt, SalesReceiptsApi } from '@/documents/api'
import type { EditLocksApi } from '@/editlock/api'
import SalesReceiptsView from './SalesReceiptsView.vue'

describe('SalesReceiptsView', () => {
  it('lists receipts, creates a draft, edits under a lease, and confirms a void', async () => {
    const draft: SalesReceipt = {
      id: 17, record_id: 'receipt-native', sales_receipt_no: 'SR-000017', receipt_date: '2026-11-05',
      deposit_to_account_id: 2, deposit_account_name: 'Undeposited Funds', payment_method_name: 'Cash',
      reference: '', memo: '', status: 'draft', subtotal_cents: 1234,
      updated: '2026-11-05 00:00:00.000Z',
      tax_cents: 0, total_cents: 1234,
      lines: [{ id: 18, line_order: 0, account_id: 1, item_id: 28, description: 'Counter sale',
        account_label: '4000 — Sales', tax_label: 'State sales tax', secondary_tax_label: 'City sales tax',
        quantity: '1', unit_price_cents: 1234, line_tax_cents: 0, line_subtotal_cents: 1234, line_total_cents: 1234 }],
    }
    let live = draft
    const createSalesReceipt = vi.fn(async () => live)
    const updateSalesReceipt = vi.fn(async () => live)
    const runSalesReceiptAction = vi.fn(async (_, __, action) => {
      live = { ...live, status: action === 'post' ? 'posted' : 'voided' }
      return live
    })
    const api: SalesReceiptsApi = {
      listSalesReceipts: vi.fn(async () => ({ items: [live] })),
      getSalesReceipt: vi.fn(async () => live),
      getSalesReceiptOptions: vi.fn(async () => ({
        today: '2026-11-05', next_number: 'SR-000017', customers: [], payment_methods: [], tax_codes: [],
        bundle_components: [{ bundle_id: 30, item_id: 28, quantity: '2' }],
        accounts: [
          { id: 1, code: '4000', name: 'Sales', type: 'income', subtype: 'income', active: true },
          { id: 2, code: '1200', name: 'Undeposited Funds', type: 'asset', subtype: 'undeposited_funds', active: true },
        ],
        items: [
          { id: 28, name: 'Widget', description: 'Counter sale', income_account_id: 1,
            default_price_cents: 1234, track_inventory: true, active: true },
          { id: 30, name: 'Widget bundle', description: '', income_account_id: 0, default_price_cents: 0, active: true },
        ],
      })),
      createSalesReceipt, updateSalesReceipt, runSalesReceiptAction,
      deleteSalesReceipt: vi.fn(),
    }
    const locks: EditLocksApi = {
      acquire: vi.fn(async () => ({ acquired: true, enabled: true, token: 'held-token', version: 'held-version' })),
      heartbeat: vi.fn(),
      release: vi.fn(),
    }
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/:company/sales-receipts', name: 'sales-receipts', component: SalesReceiptsView },
        { path: '/:company/sales-receipts/create', name: 'sales-receipts-create', component: SalesReceiptsView },
        { path: '/:company/sales-receipts/:id', name: 'sales-receipts-show', component: SalesReceiptsView },
        { path: '/:company/sales-receipts/:id/edit', name: 'sales-receipts-edit', component: SalesReceiptsView },
      ],
    })
    await router.push('/acme/sales-receipts')
    const wrapper = mount(SalesReceiptsView, {
      props: { api, locks },
      global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
    })
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('SR-000017')
      await router.push('/acme/sales-receipts/create')
      await flushPromises()
      expect(wrapper.text()).toContain('New sales receipt')
      await selectCombo(wrapper.get('[data-testid="sales-receipt-line-item"]'), '30')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(createSalesReceipt).toHaveBeenCalledWith('acme', expect.objectContaining({
        receipt_date: '2026-11-05', deposit_to_account_id: 2, post: false,
        lines: [expect.objectContaining({ item_id: 28, account_id: 1, quantity: '2', unit_price_cents: 1234 })],
      }))
      expect(router.currentRoute.value.name).toBe('sales-receipts-show')
      const line = wrapper.get('[data-testid="sales-receipt-show-line"]')
      expect(line.findAll('td').map((cell) => cell.text())).toEqual([
        'Counter sale', '4000 — Sales', '1', '12.34', 'State sales tax City sales tax', '12.34',
      ])
      expect(wrapper.text()).toContain('Deposited to Undeposited Funds')

      await router.push('/acme/sales-receipts/17/edit')
      await flushPromises()
      expect(locks.acquire).toHaveBeenCalledWith('acme', 'sales_receipts', 'receipt-native', false)
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      expect(updateSalesReceipt).toHaveBeenCalledWith('acme', 17, expect.anything(), { token: 'held-token', version: 'held-version' })

      const click = async (name: string) => {
        const button = wrapper.findAll('button').find((node) => node.text() === name)
        expect(button).toBeDefined()
        await button!.trigger('click')
        await flushPromises()
      }
      const actions = () => wrapper.get('[data-testid="sales-receipt-actions-menu"]').trigger('click')
      await actions()
      await click('Post')
      await actions()
      await click('Void')
      expect(runSalesReceiptAction).toHaveBeenCalledTimes(1)
      await wrapper.get('dialog').trigger('cancel')
      expect(wrapper.find('dialog').exists()).toBe(false)
      expect(runSalesReceiptAction).toHaveBeenCalledTimes(1)
      await actions()
      await click('Void')
      await click('Confirm void')
      expect(runSalesReceiptAction).toHaveBeenLastCalledWith('acme', 17, 'void', { token: 'held-token', version: 'held-version' })
      expect(wrapper.findAll('dd').map((field) => field.text())).toContain('Void')
    } finally {
      wrapper.unmount()
    }
  })
})
