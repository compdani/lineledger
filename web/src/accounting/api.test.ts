import { describe, expect, it } from 'vitest'
import {
  AccountingApiError,
  centsToDecimalString,
  createAccountingApi,
  formatCents,
  parseDecimalToCents,
  type AccountSummary,
  type AccountingApi,
} from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function installFetch(
  respond: (call: CapturedCall) => Response,
): { calls: CapturedCall[]; fetchImpl: typeof fetch } {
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
  api: AccountingApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createAccountingApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function account(id: number, code: string, name: string): AccountSummary {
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
  }
}

describe('accounting API client', () => {
  it('lists accounts with the code/name search and inactive switch, with the staff token and no JSON content type on GET', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [account(1, '1000', 'Cash')], next_after: null }))

    await api.listAccounts('acme', { q: 'cash', inactive: true })

    expect(calls).toHaveLength(1)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/accounts`)
    expect(url.searchParams.get('q')).toBe('cash')
    expect(url.searchParams.get('inactive')).toBe('1')
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('loads every account in one complete answer', async () => {
    const first = account(1, '1000', 'Cash')
    const second = account(2, '1010', 'Chequing')
    const { api, calls } = client(() => jsonResponse({ items: [first, second], next_after: null }))

    const items = await api.listAllAccounts('acme')

    expect(items.map((item) => item.id)).toEqual([1, 2])
    expect(calls).toHaveLength(1)
    expect(new URL(calls[0].url, 'http://line.test').searchParams.get('q')).toBeNull()
  })

  it('creates an account with a JSON body that never carries an ID', async () => {
    const { api, calls } = client(() => jsonResponse(account(7, '1100', 'Receivables'), 201))

    const saved = await api.createAccount('acme', {
      code: '1100',
      name: 'Receivables',
      subtype: 'accounts_receivable',
      description: '',
      parent_id: 0,
      active: true,
    })

    expect(saved.id).toBe(7)
    expect(calls[0].url).toBe(`${BASE}/accounts`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      code: '1100',
      name: 'Receivables',
      subtype: 'accounts_receivable',
      description: '',
      parent_id: 0,
      active: true,
    })
    expect(JSON.parse(String(calls[0].body))).not.toHaveProperty('id')
  })

  it('merges an account with the target id in the action body', async () => {
    const survivor = account(2, '1100', 'Accounts Receivable')
    const { api, calls } = client(() =>
      jsonResponse({ survivor, loser_id: 1, moved: { 'invoice_lines.account': 3 } }),
    )

    const result = await api.mergeAccount('acme', 1, 2)

    expect(result.survivor.id).toBe(2)
    expect(result.moved['invoice_lines.account']).toBe(3)
    expect(calls[0].url).toBe(`${BASE}/accounts/1/actions/merge`)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual({ target_id: 2 })
  })

  it('updates an account with expected_updated in a PUT body', async () => {
    const { api, calls } = client(() => jsonResponse(account(7, '1100', 'Receivables')))

    await api.updateAccount('acme', 7, {
      expected_updated: '2026-01-01 00:00:00.000Z',
      code: '1100',
      name: 'Receivables',
      subtype: 'accounts_receivable',
      description: 'Trade',
      parent_id: 3,
      active: false,
    })

    expect(calls[0].url).toBe(`${BASE}/accounts/7`)
    expect(calls[0].method).toBe('PUT')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      expected_updated: '2026-01-01 00:00:00.000Z',
      code: '1100',
      name: 'Receivables',
      subtype: 'accounts_receivable',
      description: 'Trade',
      parent_id: 3,
      active: false,
    })
  })

  it('lists and loads journal entries', async () => {
    const summary = {
      id: 9,
      entry_no: 'JE-000009',
      date: '2026-02-01',
      memo: 'Adjustment',
      revision: 2,
      posted: false,
      voided: false,
    }
    const { api, calls } = client((call) => {
      if (call.url.includes('/journal-entries/9')) {
        return jsonResponse({
          ...summary,
          lines: [{ id: 1, account_id: 4, debit_cents: 1000, credit_cents: 0, memo: '' }],
        })
      }
      return jsonResponse({ items: [summary], next_before: 9 })
    })

    const page = await api.listJournals('acme', { q: 'RENT', status: 'posted', page: 2, per_page: 25 })
    expect(page.items).toHaveLength(1)
    const listURL = new URL(calls[0].url, 'http://line.test')
    expect(listURL.pathname).toBe(`${BASE}/journal-entries`)
    expect(listURL.searchParams.get('q')).toBe('RENT')
    expect(listURL.searchParams.get('status')).toBe('posted')
    expect(listURL.searchParams.get('page')).toBe('2')
    expect(listURL.searchParams.get('per_page')).toBe('25')

    const detail = await api.getJournal('acme', 9)
    expect(detail.lines).toHaveLength(1)
    expect(calls[1].url).toBe(`${BASE}/journal-entries/9`)
    expect(calls[1].method).toBe('GET')
  })

  it('creates a journal with an auto-generated unique Idempotency-Key', async () => {
    const result = {
      entry_id: 9,
      entry_no: 'JE-000009',
      revision: 1,
      posted: false,
      reversal_id: 0,
      replayed: false,
    }
    const { api, calls } = client(() => jsonResponse(result, 201))
    const payload = {
      date: '2026-02-01',
      memo: 'Adjustment',
      lines: [
        { account_id: 4, debit_cents: 1000, credit_cents: 0, memo: '' },
        { account_id: 5, debit_cents: 0, credit_cents: 1000, memo: '' },
      ],
    }

    await api.createJournal('acme', payload)
    await api.createJournal('acme', payload)
    await api.createJournal('acme', payload, 'fixed-key')

    expect(calls[0].url).toBe(`${BASE}/journal-entries`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toEqual(payload)
    const firstKey = calls[0].headers.get('idempotency-key')
    const secondKey = calls[1].headers.get('idempotency-key')
    expect(firstKey).toBeTruthy()
    expect(secondKey).toBeTruthy()
    expect(firstKey).not.toBe(secondKey)
    expect(calls[2].headers.get('idempotency-key')).toBe('fixed-key')
  })

  it('updates a journal with a revision and runs post/void/reverse actions', async () => {
    const result = {
      entry_id: 9,
      entry_no: 'JE-000009',
      revision: 2,
      posted: true,
      reversal_id: 10,
      replayed: false,
    }
    const { api, calls } = client(() => jsonResponse(result))

    await api.updateJournal(
      'acme',
      9,
      {
        revision: 1,
        date: '2026-02-02',
        memo: 'Updated',
        lines: [
          { account_id: 4, debit_cents: 500, credit_cents: 0, memo: '' },
          { account_id: 5, debit_cents: 0, credit_cents: 500, memo: '' },
        ],
      },
      'edit-key',
    )
    await api.runJournalAction('acme', 9, 'post', { revision: 2 }, 'post-key')
    await api.runJournalAction('acme', 9, 'void', { revision: 3, confirm_warnings: true })
    await api.runJournalAction('acme', 9, 'reverse', { revision: 4, date: '2026-02-28' })

    expect(calls.map((call) => [call.url, call.method])).toEqual([
      [`${BASE}/journal-entries/9`, 'PATCH'],
      [`${BASE}/journal-entries/9/actions/post`, 'POST'],
      [`${BASE}/journal-entries/9/actions/void`, 'POST'],
      [`${BASE}/journal-entries/9/actions/reverse`, 'POST'],
    ])
    expect(calls[0].headers.get('idempotency-key')).toBe('edit-key')
    expect(calls[1].headers.get('idempotency-key')).toBe('post-key')
    expect(calls[2].headers.get('idempotency-key')).toBeTruthy()
    expect(JSON.parse(String(calls[0].body)).revision).toBe(1)
    expect(JSON.parse(String(calls[1].body))).toEqual({ revision: 2 })
    expect(JSON.parse(String(calls[2].body))).toEqual({ revision: 3, confirm_warnings: true })
    expect(JSON.parse(String(calls[3].body))).toEqual({ revision: 4, date: '2026-02-28' })
  })

  it('requests the fiscal or cumulative trial balance with as_of', async () => {
    const report = {
      as_of: '2026-02-28',
      accounts: [],
      total_debit_cents: 0,
      total_credit_cents: 0,
    }
    const { api, calls } = client(() => jsonResponse(report))

    await api.getTrialBalance('acme', '2026-02-28', 'fiscal')
    await api.getTrialBalance('acme', '2026-02-28', 'cumulative')

    const fiscal = new URL(calls[0].url, 'http://line.test')
    const cumulative = new URL(calls[1].url, 'http://line.test')
    expect(fiscal.pathname).toBe(`${BASE}/reports/trial-balance`)
    expect(fiscal.searchParams.get('as_of')).toBe('2026-02-28')
    expect(cumulative.pathname).toBe(`${BASE}/ledger/trial-balance`)
    expect(cumulative.searchParams.get('as_of')).toBe('2026-02-28')
  })

  it('surfaces server errors and network failures', async () => {
    const conflict = client(() => jsonResponse({ message: 'The account changed.' }, 409))
    const error = await conflict.api.createAccount('acme', {
      code: '1000',
      name: 'Cash',
      subtype: 'bank',
      description: '',
      parent_id: 0,
      active: true,
    }).catch((err: unknown) => err)
    expect(error).toBeInstanceOf(AccountingApiError)
    expect((error as AccountingApiError).status).toBe(409)
    expect((error as AccountingApiError).message).toBe('The account changed.')

    const offline = createAccountingApi({
      token: () => 'staff-token',
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
    })
    const networkError = await offline
      .listJournals('acme')
      .catch((err: unknown) => err)
    expect(networkError).toBeInstanceOf(AccountingApiError)
    expect((networkError as AccountingApiError).status).toBe(0)
  })
})

describe('exact cent formatting', () => {
  it('formats integer cents with grouping and two decimals', () => {
    expect(formatCents(0)).toBe('0.00')
    expect(formatCents(5)).toBe('0.05')
    expect(formatCents(100)).toBe('1.00')
    expect(formatCents(123456)).toBe('1,234.56')
    expect(formatCents(123456789)).toBe('1,234,567.89')
    expect(formatCents(-123456)).toBe('-1,234.56')
    expect(formatCents(Number.NaN)).toBe('')
    expect(formatCents(1.5)).toBe('')
  })

  it('converts cents back to an ungrouped decimal string', () => {
    expect(centsToDecimalString(0)).toBe('0.00')
    expect(centsToDecimalString(5)).toBe('0.05')
    expect(centsToDecimalString(123456)).toBe('1234.56')
    expect(centsToDecimalString(-123456)).toBe('-1234.56')
  })

  it('parses decimal strings to exact integer cents', () => {
    expect(parseDecimalToCents('0')).toBe(0)
    expect(parseDecimalToCents('1')).toBe(100)
    expect(parseDecimalToCents('1.2')).toBe(120)
    expect(parseDecimalToCents('1.23')).toBe(123)
    expect(parseDecimalToCents(' 1,234.56 ')).toBeNull()
    expect(parseDecimalToCents('1234.56')).toBe(123456)
    expect(parseDecimalToCents('-12.34')).toBe(-1234)
    expect(parseDecimalToCents('+0.01')).toBe(1)
    expect(parseDecimalToCents('.5')).toBe(50)
    expect(parseDecimalToCents('1.234')).toBeNull()
    expect(parseDecimalToCents('1e3')).toBeNull()
    expect(parseDecimalToCents('')).toBeNull()
    expect(parseDecimalToCents('abc')).toBeNull()
    expect(parseDecimalToCents('90071992547409.92')).toBeNull()
  })

  it('round trips every value through parse and format', () => {
    for (const cents of [0, 1, 99, 100, 101, 123456789, -123456]) {
      expect(parseDecimalToCents(centsToDecimalString(cents))).toBe(cents)
    }
  })
})
