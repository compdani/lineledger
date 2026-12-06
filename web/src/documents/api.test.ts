import { describe, expect, it } from 'vitest'
import {
  DocumentsApiError,
  createDocumentsApi,
  lineSubtotalCents,
  parseQuantityToScaledUnits,
  type DocumentsApi,
  type InvoiceWritePayload,
} from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function installFetch(respond: (call: CapturedCall) => Response): {
  calls: CapturedCall[]
  fetchImpl: typeof fetch
} {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      headers: new Headers(init?.headers),
      body: init?.body,
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

function client(respond: (call: CapturedCall) => Response): {
  api: DocumentsApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createDocumentsApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function invoiceBody() {
  return {
    id: 5,
    contact_id: 9,
    invoice_no: 'INV-000005',
    invoice_date: '2026-03-01',
    due_date: '2026-03-31',
    status: 'draft',
    subtotal_cents: 1000,
    tax_cents: 130,
    total_cents: 1130,
    amount_paid_cents: 0,
    memo: '',
    lines: [],
    updated: '2026-03-01 00:00:00.000Z',
  }
}

describe('documents API client', () => {
  it('lists invoices with the staff token and no JSON content type on GET', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [invoiceBody()] }))

    const page = await api.listInvoices('acme')

    expect(page.items).toHaveLength(1)
    expect(calls).toHaveLength(1)
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/invoices`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('creates a draft invoice with exact cent line amounts', async () => {
    const { api, calls } = client(() => jsonResponse(invoiceBody(), 201))
    const payload: InvoiceWritePayload = {
      contact_id: 9,
      invoice_date: '2026-03-01',
      due_date: '2026-03-31',
      memo: 'March work',
      lines: [
        {
          account_id: 3,
          description: 'Consulting',
          quantity: '2.5',
          unit_price_cents: 12000,
          line_tax_cents: 3900,
        },
      ],
    }

    const saved = await api.createInvoice('acme', payload)

    expect(saved.id).toBe(5)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual(payload)
    expect(calls[0].headers.get('content-type')).toBe('application/json')
  })

  it('posts an invoice through its action path', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ ...invoiceBody(), status: 'posted', invoice_no: 'INV-000005' }),
    )

    const result = await api.runInvoiceAction('acme', 5, 'post')

    expect(result.status).toBe('posted')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(
      `${BASE}/invoices/5/actions/post`,
    )
    expect(calls[0].method).toBe('POST')
  })

  it('creates and posts a customer receipt applied to one invoice', async () => {
    const receipt = {
      id: 12,
      contact_id: 9,
      receipt_no: 'REC-000012',
      receipt_date: '2026-03-15',
      deposit_to_account_id: 1,
      reference: 'CHQ 40',
      amount_cents: 1130,
      memo: '',
      status: 'draft',
      applications: [{ invoice_id: 5, amount_cents: 1130 }],
      updated: '2026-03-15 00:00:00.000Z',
    }
    const { api, calls } = client(() => jsonResponse(receipt, 201))
    const payload = {
      contact_id: 9,
      receipt_date: '2026-03-15',
      deposit_to_account_id: 1,
      reference: 'CHQ 40',
      amount_cents: 1130,
      applications: [{ invoice_id: 5, amount_cents: 1130 }],
    }

    const created = await api.createCustomerReceipt('acme', payload)
    await api.runCustomerReceiptAction('acme', created.id, 'post')

    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/customer-receipts`)
    expect(JSON.parse(String(calls[0].body))).toEqual(payload)
    expect(new URL(calls[1].url, 'http://line.test').pathname).toBe(
      `${BASE}/customer-receipts/12/actions/post`,
    )
  })

  it('lists and creates bills, then records and posts a bill payment', async () => {
    const bill = {
      id: 7,
      contact_id: 4,
      bill_type: 'vendor',
      bill_no: 'BILL-000007',
      vendor_reference: 'V-99',
      bill_date: '2026-02-01',
      due_date: '2026-02-28',
      status: 'draft',
      subtotal_cents: 5000,
      tax_cents: 650,
      total_cents: 5650,
      amount_paid_cents: 0,
      memo: '',
      lines: [],
      updated: '2026-02-01 00:00:00.000Z',
    }
    const payment = {
      id: 21,
      contact_id: 4,
      payment_type: 'bill_payment',
      payment_no: 'PAY-000021',
      payment_date: '2026-02-10',
      paid_from_account_id: 1,
      reference: '',
      amount_cents: 5650,
      memo: '',
      status: 'draft',
      applications: [{ bill_id: 7, amount_cents: 5650 }],
      updated: '2026-02-10 00:00:00.000Z',
    }
    const { api, calls } = client((call) => {
      if (call.method === 'GET') {
        return jsonResponse({ items: [bill] })
      }
      if (call.url.includes('bill-payments')) {
        return jsonResponse(payment, 201)
      }
      return jsonResponse(bill, 201)
    })

    const page = await api.listBills('acme')
    expect(page.items[0].vendor_reference).toBe('V-99')

    await api.createBill('acme', {
      contact_id: 4,
      bill_type: 'vendor',
      bill_no: 'BILL-000007',
      bill_date: '2026-02-01',
      lines: [
        {
          account_id: 8,
          description: 'Supplies',
          quantity: '1',
          unit_price_cents: 5000,
          line_tax_cents: 650,
        },
      ],
    })

    const created = await api.createBillPayment('acme', {
      contact_id: 4,
      payment_date: '2026-02-10',
      paid_from_account_id: 1,
      amount_cents: 5650,
      applications: [{ bill_id: 7, amount_cents: 5650 }],
    })
    await api.runBillPaymentAction('acme', created.id, 'post')

    expect(calls.map((call) => call.method)).toEqual(['GET', 'POST', 'POST', 'POST'])
    expect(new URL(calls[2].url, 'http://line.test').pathname).toBe(`${BASE}/bill-payments`)
    expect(new URL(calls[3].url, 'http://line.test').pathname).toBe(
      `${BASE}/bill-payments/21/actions/post`,
    )
  })

  it('requests the aging report for a kind and as-of date', async () => {
    const report = {
      as_of: '2026-04-30',
      kind: 'payable',
      rows: [],
      totals: { current: 0, b1_30: 0, b31_60: 0, b61_90: 0, b90_plus: 0, total: 0 },
    }
    const { api, calls } = client(() => jsonResponse(report))

    const result = await api.getAgingReport('acme', '2026-04-30', 'payable')

    expect(result.kind).toBe('payable')
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/reports/aging`)
    expect(url.searchParams.get('kind')).toBe('payable')
    expect(url.searchParams.get('as_of')).toBe('2026-04-30')
  })

  it('surfaces server messages and network failures', async () => {
    const server = client(() => jsonResponse({ message: 'Choose a customer.' }, 400))
    await expect(
      server.api.createInvoice('acme', {
        contact_id: 0,
        invoice_date: '2026-03-01',
        lines: [],
      }),
    ).rejects.toMatchObject({ status: 400, message: 'Choose a customer.' })

    const offline = createDocumentsApi({
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
      token: () => 'staff-token',
    })
    const err = await offline.listInvoices('acme').catch((caught: unknown) => caught)
    expect(err).toBeInstanceOf(DocumentsApiError)
    expect((err as DocumentsApiError).status).toBe(0)
  })
})

describe('document line math', () => {
  it('parses quantities to ten-thousandths exactly', () => {
    expect(parseQuantityToScaledUnits('1')).toBe(10000)
    expect(parseQuantityToScaledUnits('2.5')).toBe(25000)
    expect(parseQuantityToScaledUnits('0.0001')).toBe(1)
    expect(parseQuantityToScaledUnits('1.23456')).toBeNull()
    expect(parseQuantityToScaledUnits('abc')).toBeNull()
  })

  it('multiplies unit cents by quantity and truncates like TaxCalculator::line', () => {
    expect(lineSubtotalCents(12000, '2.5')).toBe(30000)
    expect(lineSubtotalCents(1001, '2')).toBe(2002)
    expect(lineSubtotalCents(333, '0.3333')).toBe(110)
    expect(lineSubtotalCents(1, '0.5')).toBe(0)
    expect(lineSubtotalCents(-333, '0.3333')).toBe(-110)
    expect(lineSubtotalCents(100, 'nope')).toBeNull()
  })
})
