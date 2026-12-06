import { describe, expect, it, vi } from 'vitest'
import { createDocumentsApi, type PurchaseOrderResult, type VendorCreditResult } from '@/documents/api'

const order: PurchaseOrderResult = {
  id: 7,
  contact_id: 4,
  po_no: 'PO-000007',
  po_date: '2026-01-05',
  expected_date: '',
  status: 'partial',
  subtotal_cents: 100000,
  tax_cents: 5000,
  total_cents: 105000,
  memo: '',
  vendor_message: '',
  ship_to: '',
  lines: [
    {
      id: 11,
      account_id: 5,
      description: 'Widget',
      quantity: '10.0000',
      unit_price_cents: 10000,
      line_subtotal_cents: 100000,
      line_tax_cents: 5000,
      secondary_tax_cents: 0,
      line_total_cents: 105000,
      line_order: 0,
      qty_billed: '4.0000',
      qty_backordered: '6.0000',
    },
  ],
  updated: '2026-01-05 00:00:00.000Z',
}

const credit: VendorCreditResult = {
  id: 9,
  contact_id: 4,
  vendor_credit_no: 'VC-000009',
  vendor_credit_date: '2026-01-12',
  status: 'draft',
  subtotal_cents: 10000,
  tax_cents: 0,
  total_cents: 10000,
  memo: '',
  vendor_message: '',
  lines: [],
  updated: '2026-01-12 00:00:00.000Z',
}

function setup() {
  const calls: Array<{ url: string; init: RequestInit }> = []
  const fetchImpl = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input)
    calls.push({ url, init })
    const body = url.includes('/purchase-orders?')
      ? { items: [order] }
      : url.endsWith('/vendor-credits')
        ? { items: [credit] }
        : url.includes('/purchase-orders/7/actions/receive')
          ? { id: 30, bill_no: 'BILL-000030', status: 'draft', lines: [] }
          : url.endsWith('/purchase-orders/7')
            ? order
            : url.endsWith('/vendor-credits/9') || url.includes('/vendor-credits/9/actions/')
              ? { ...credit, status: url.includes('/post') ? 'posted' : credit.status }
              : {}
    return new Response(JSON.stringify(body), {
      status: init.method === 'POST' ? 201 : 200,
      headers: { 'Content-Type': 'application/json' },
    })
  })
  const api = createDocumentsApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls, fetchImpl }
}

describe('purchasing document API', () => {
  it('lists, saves, receives, cancels, and deletes purchase orders at the staff paths', async () => {
    const { api, calls } = setup()
    expect((await api.listPurchaseOrders('acme', 'partial')).items[0].po_no).toBe('PO-000007')
    expect(calls[0].url).toBe('/api/lineledger/companies/acme/purchase-orders?status=partial')

    await api.createPurchaseOrder('acme', {
      contact_id: 4,
      po_date: '2026-01-05',
      lines: [{ account_id: 5, description: 'Widget', quantity: '10', unit_price_cents: 10000 }],
    })
    expect(calls[1].url).toBe('/api/lineledger/companies/acme/purchase-orders')
    expect(calls[1].init.method).toBe('POST')

    await api.updatePurchaseOrder('acme', 7, {
      contact_id: 4,
      po_date: '2026-01-05',
      lines: [{ account_id: 5, description: 'Widget', quantity: '10', unit_price_cents: 10000 }],
    })
    expect(calls[2].url).toBe('/api/lineledger/companies/acme/purchase-orders/7')
    expect(calls[2].init.method).toBe('PUT')

    const bill = await api.receivePurchaseOrder('acme', 7, [{ line_id: 11, quantity: '6' }])
    expect(calls[3].url).toBe('/api/lineledger/companies/acme/purchase-orders/7/actions/receive')
    expect(JSON.parse(String(calls[3].init.body))).toEqual({ lines: [{ line_id: 11, quantity: '6' }] })
    expect(bill.bill_no).toBe('BILL-000030')

    await api.runPurchaseOrderAction('acme', 7, 'cancel')
    expect(calls[4].url).toBe('/api/lineledger/companies/acme/purchase-orders/7/actions/cancel')

    await api.deletePurchaseOrder('acme', 7)
    expect(calls[5].url).toBe('/api/lineledger/companies/acme/purchase-orders/7')
    expect(calls[5].init.method).toBe('DELETE')
  })

  it('lists, saves, posts, voids, and deletes vendor credits at the staff paths', async () => {
    const { api, calls } = setup()
    expect((await api.listVendorCredits('acme')).items[0].vendor_credit_no).toBe('VC-000009')
    expect(calls[0].url).toBe('/api/lineledger/companies/acme/vendor-credits')

    await api.createVendorCredit('acme', {
      contact_id: 4,
      vendor_credit_date: '2026-01-12',
      lines: [{ account_id: 5, description: 'Return', quantity: '2', unit_price_cents: 5000 }],
    })
    expect(calls[1].url).toBe('/api/lineledger/companies/acme/vendor-credits')

    await api.updateVendorCredit('acme', 9, {
      contact_id: 4,
      vendor_credit_date: '2026-01-12',
      lines: [{ account_id: 5, description: 'Return', quantity: '2', unit_price_cents: 5000 }],
    })
    expect(calls[2].url).toBe('/api/lineledger/companies/acme/vendor-credits/9')

    const posted = await api.runVendorCreditAction('acme', 9, 'post')
    expect(calls[3].url).toBe('/api/lineledger/companies/acme/vendor-credits/9/actions/post')
    expect(posted.status).toBe('posted')

    await api.runVendorCreditAction('acme', 9, 'void')
    expect(calls[4].url).toBe('/api/lineledger/companies/acme/vendor-credits/9/actions/void')

    await api.deleteVendorCredit('acme', 9)
    expect(calls[5].url).toBe('/api/lineledger/companies/acme/vendor-credits/9')
    expect(calls[5].init.method).toBe('DELETE')
  })
})
