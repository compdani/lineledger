import { describe, expect, it } from 'vitest'
import {
  ReportsApiError,
  createReportsApi,
  type ChequeWritePayload,
  type DepositWritePayload,
  type ReportsApi,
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
  api: ReportsApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createReportsApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function depositBody() {
  return {
    id: 3,
    bank_account_id: 1,
    deposit_no: 'DEP-000003',
    deposit_date: '2026-05-01',
    amount_cents: 12500,
    status: 'draft',
    memo: 'May deposits',
    lines: [{ account_id: 4, description: 'Sales', amount_cents: 12500 }],
    updated: '2026-05-01 00:00:00.000Z',
  }
}

function chequeBody() {
  return {
    id: 8,
    bank_account_id: 1,
    payee_name: 'Hydro One',
    cheque_no: 'CHQ-000008',
    cheque_date: '2026-05-02',
    amount_cents: 5650,
    status: 'draft',
    memo: '',
    lines: [{ account_id: 7, description: 'Utilities', amount_cents: 5000, tax_cents: 650 }],
    updated: '2026-05-02 00:00:00.000Z',
  }
}

describe('reports API client', () => {
  it('lists deposits with the staff token and no JSON content type on GET', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [depositBody()] }))

    const page = await api.listDeposits('acme')

    expect(page.items).toHaveLength(1)
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/deposits`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('creates a deposit with signed cent line amounts', async () => {
    const { api, calls } = client(() => jsonResponse(depositBody(), 201))
    const payload: DepositWritePayload = {
      bank_account_id: 1,
      deposit_date: '2026-05-01',
      memo: 'May deposits',
      lines: [
        { account_id: 4, description: 'Sales', amount_cents: 13000 },
        { account_id: 9, description: 'Bank fee', amount_cents: -500 },
      ],
    }

    const saved = await api.createDeposit('acme', payload)

    expect(saved.id).toBe(3)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual(payload)
    expect(calls[0].headers.get('content-type')).toBe('application/json')
  })

  it('posts a deposit through its action path', async () => {
    const { api, calls } = client(() => jsonResponse({ ...depositBody(), status: 'posted' }))

    const result = await api.runDepositAction('acme', 3, 'post')

    expect(result.status).toBe('posted')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(
      `${BASE}/deposits/3/actions/post`,
    )
    expect(calls[0].method).toBe('POST')
  })

  it('lists and creates cheques, then voids one', async () => {
    const { api, calls } = client((call) => {
      if (call.method === 'GET') {
        return jsonResponse({ items: [chequeBody()] })
      }
      if (call.url.endsWith('/void')) {
        return jsonResponse({ ...chequeBody(), status: 'voided' })
      }
      return jsonResponse(chequeBody(), 201)
    })
    const payload: ChequeWritePayload = {
      bank_account_id: 1,
      payee_name: 'Hydro One',
      cheque_date: '2026-05-02',
      lines: [{ account_id: 7, description: 'Utilities', amount_cents: 5000, tax_cents: 650 }],
    }

    const page = await api.listCheques('acme')
    expect(page.items[0].payee_name).toBe('Hydro One')

    await api.createCheque('acme', payload)
    const voided = await api.runChequeAction('acme', 8, 'void')

    expect(voided.status).toBe('voided')
    expect(calls.map((call) => call.method)).toEqual(['GET', 'POST', 'POST'])
    expect(new URL(calls[1].url, 'http://line.test').pathname).toBe(`${BASE}/cheques`)
    expect(JSON.parse(String(calls[1].body))).toEqual(payload)
    expect(new URL(calls[2].url, 'http://line.test').pathname).toBe(
      `${BASE}/cheques/8/actions/void`,
    )
  })

  it('requests the account register with from and to dates', async () => {
    const register = {
      account_id: 1,
      account_code: '1000',
      account_name: 'Chequing',
      opening_balance_cents: 50000,
      closing_balance_cents: 62500,
      entries: [],
    }
    const { api, calls } = client(() => jsonResponse(register))

    const result = await api.getAccountRegister('acme', 1, '2026-05-01', '2026-05-31')

    expect(result.closing_balance_cents).toBe(62500)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/accounts/1/register`)
    expect(url.searchParams.get('from')).toBe('2026-05-01')
    expect(url.searchParams.get('to')).toBe('2026-05-31')
  })

  it('lists and creates fixed assets', async () => {
    const asset = {
      id: 11,
      asset_no: 'FA-000011',
      name: 'Delivery van',
      acquired_date: '2026-01-15',
      in_service_date: '2026-02-01',
      cost_cents: 4000000,
      salvage_value_cents: 400000,
      useful_life_months: 60,
      accumulated_depreciation_cents: 0,
      status: 'active',
      updated: '2026-01-15 00:00:00.000Z',
    }
    const { api, calls } = client((call) =>
      call.method === 'GET' ? jsonResponse({ items: [asset] }) : jsonResponse(asset, 201),
    )
    const payload = {
      name: 'Delivery van',
      asset_account_id: 10,
      accum_depreciation_account_id: 11,
      depreciation_expense_account_id: 12,
      acquired_date: '2026-01-15',
      in_service_date: '2026-02-01',
      cost_cents: 4000000,
      salvage_value_cents: 400000,
      useful_life_months: 60,
    }

    const page = await api.listAssets('acme')
    expect(page.items[0].name).toBe('Delivery van')

    await api.createAsset('acme', payload)

    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/assets`)
    expect(new URL(calls[1].url, 'http://line.test').pathname).toBe(`${BASE}/assets`)
    expect(JSON.parse(String(calls[1].body))).toEqual(payload)
  })

  it('posts one month of depreciation and reports an already-posted period', async () => {
    const { api, calls } = client(() =>
      jsonResponse({
        asset: { id: 11, name: 'Delivery van' },
        period: '2026-06',
        amount_cents: 60000,
        journal_entry_id: 42,
        already_posted: false,
      }),
    )

    const result = await api.depreciateAsset('acme', 11, '2026-06')

    expect(result.amount_cents).toBe(60000)
    expect(result.already_posted).toBe(false)
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(
      `${BASE}/assets/11/actions/depreciate`,
    )
    expect(JSON.parse(String(calls[0].body))).toEqual({ period: '2026-06' })
  })

  it('disposes an asset with proceeds and a gain/loss account', async () => {
    const { api, calls } = client(() =>
      jsonResponse({
        asset: { id: 11, status: 'disposed' },
        gain_loss_cents: -25000,
        journal_entry_id: 43,
      }),
    )
    const payload = {
      disposal_date: '2026-07-01',
      proceeds_cents: 150000,
      proceeds_account_id: 1,
      gain_loss_account_id: 20,
      memo: 'Sold',
    }

    const result = await api.disposeAsset('acme', 11, payload)

    expect(result.gain_loss_cents).toBe(-25000)
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(
      `${BASE}/assets/11/actions/dispose`,
    )
    expect(JSON.parse(String(calls[0].body))).toEqual(payload)
  })

  it('requests the Profit & Loss over a date range', async () => {
    const report = {
      from: '2026-01-01',
      to: '2026-03-31',
      income: [],
      cost_of_goods_sold: [],
      expenses: [],
      total_income_cents: 0,
      total_cogs_cents: 0,
      gross_profit_cents: 0,
      total_expenses_cents: 0,
      net_income_cents: 0,
    }
    const { api, calls } = client(() => jsonResponse(report))

    const result = await api.getProfitAndLoss('acme', '2026-01-01', '2026-03-31')

    expect(result.net_income_cents).toBe(0)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/reports/profit-and-loss`)
    expect(url.searchParams.get('from')).toBe('2026-01-01')
    expect(url.searchParams.get('to')).toBe('2026-03-31')
  })

  it('requests the Balance Sheet as of a date', async () => {
    const report = {
      as_of: '2026-03-31',
      assets: [],
      liabilities: [],
      equity: [],
      current_net_income_cents: 0,
      total_assets_cents: 0,
      total_liabilities_cents: 0,
      total_equity_cents: 0,
      balanced: true,
    }
    const { api, calls } = client(() => jsonResponse(report))

    const result = await api.getBalanceSheet('acme', '2026-03-31')

    expect(result.balanced).toBe(true)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/reports/balance-sheet`)
    expect(url.searchParams.get('as_of')).toBe('2026-03-31')
  })

  it('surfaces server messages and network failures', async () => {
    const server = client(() => jsonResponse({ message: 'Choose a bank account.' }, 400))
    await expect(
      server.api.createDeposit('acme', {
        bank_account_id: 0,
        deposit_date: '2026-05-01',
        lines: [],
      }),
    ).rejects.toMatchObject({ status: 400, message: 'Choose a bank account.' })

    const offline = createReportsApi({
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
      token: () => 'staff-token',
    })
    const err = await offline.listDeposits('acme').catch((caught: unknown) => caught)
    expect(err).toBeInstanceOf(ReportsApiError)
    expect((err as ReportsApiError).status).toBe(0)
  })
})
