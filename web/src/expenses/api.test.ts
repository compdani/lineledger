import { describe, expect, it } from 'vitest'
import {
  createExpensesApi,
  expenseConfirmationRequired,
  ExpensesApiError,
  sameExpenseAttempt,
} from '@/expenses/api'

function jsonResponse(status: number, body: unknown): Response {
  const text = body === null ? '' : JSON.stringify(body)
  return new Response(text, { status, headers: { 'Content-Type': 'application/json' } })
}

describe('expenses API client', () => {
  it('lists with filters and loads options for one expense', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createExpensesApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).includes('/options')) {
          return jsonResponse(200, {
            payment_accounts: [],
            line_accounts: [],
            payment_methods: [],
            payees: [],
            tax_codes: [],
            currency_code: 'CAD',
            today: '2026-11-27',
          })
        }
        return jsonResponse(200, { items: [] })
      },
    })

    await api.listExpenses('juniper co', {
      search: 'cafe',
      status: 'draft',
      from_date: '2026-11-01',
      to_date: '2026-11-30',
      payment_account_id: 7,
      payment_method_id: 3,
      payee_contact_id: 4,
      limit: 25,
      offset: 25,
    })
    await api.getOptions('juniper co', 15)
    await api.getOptions('juniper co', 0)

    const list = new URL(calls[0].url, 'http://local')
    expect(list.pathname).toBe('/api/lineledger/companies/juniper%20co/expenses')
    expect(list.searchParams.get('search')).toBe('cafe')
    expect(list.searchParams.get('status')).toBe('draft')
    expect(list.searchParams.get('from_date')).toBe('2026-11-01')
    expect(list.searchParams.get('to_date')).toBe('2026-11-30')
    expect(list.searchParams.get('payment_account_id')).toBe('7')
    expect(list.searchParams.get('payment_method_id')).toBe('3')
    expect(list.searchParams.get('payee_contact_id')).toBe('4')
    expect(list.searchParams.get('limit')).toBe('25')
    expect(list.searchParams.get('offset')).toBe('25')
    expect(new Headers(calls[0].init?.headers).get('Authorization')).toBe('Bearer staff-token')
    expect(calls[1].url).toContain('/expenses/options?expense_id=15')
    expect(calls[2].url.endsWith('/expenses/options')).toBe(true)
  })

  it('posts and voids with a stable key and strict JSON', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createExpensesApi({
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (init?.method === 'DELETE') {
          return new Response(null, { status: 204 })
        }
        return jsonResponse(200, { id: 9, status: 'posted', lines: [], amount_cents: 0, updated: 't' })
      },
    })

    const payload = {
      payment_account_id: 7,
      expense_date: '2026-11-27',
      payee_name: 'Cafe',
      lines: [{ account_id: 20, amount_cents: 10000, tax_code_id: 1, tax_override_cents: 0 }],
    }
    await api.createExpense('acme', payload, 'save-1')
    await api.postExpense('acme', 9, {}, 'post-open')
    await api.postExpense('acme', 9, { confirm_warnings: true }, 'post-confirm')
    await api.voidExpense('acme', 9, { void_date: '2026-11-27', confirm_warnings: true }, 'void-1')
    await api.deleteExpense('acme', 9, 'delete-1')

    expect(calls[0].init?.method).toBe('POST')
    expect(calls[0].url.endsWith('/expenses')).toBe(true)
    expect(new Headers(calls[0].init?.headers).get('Idempotency-Key')).toBe('save-1')
    expect(calls[0].init?.body).toBe(JSON.stringify(payload))
    expect(String(calls[0].init?.body)).not.toContain('expense_id')
    expect(calls[1].url).toContain('/expenses/9/actions/post')
    expect(calls[1].init?.body).toBe('{}')
    expect(new Headers(calls[1].init?.headers).get('Idempotency-Key')).toBe('post-open')
    expect(calls[2].init?.body).toBe(JSON.stringify({ confirm_warnings: true }))
    expect(new Headers(calls[2].init?.headers).get('Idempotency-Key')).toBe('post-confirm')
    expect(calls[3].url).toContain('/actions/void')
    expect(JSON.parse(String(calls[3].init?.body))).toEqual({ void_date: '2026-11-27', confirm_warnings: true })
    expect(calls[4].init?.method).toBe('DELETE')
    expect(calls[4].init?.body).toBeUndefined()
    expect(new Headers(calls[4].init?.headers).get('Idempotency-Key')).toBe('delete-1')
    expect(new Headers(calls[4].init?.headers).get('X-Edit-Lock-Token')).toBeNull()

    await api.updateExpense('acme', 9, payload, 'save-2', { token: 't'.repeat(40), version: 'v'.repeat(20) })
    const locked = new Headers(calls[5].init?.headers)
    expect(locked.get('X-Edit-Lock-Token')).toBe('t'.repeat(40))
    expect(locked.get('X-Edit-Lock-Version')).toBe('v'.repeat(20))
    expect(String(calls[5].init?.body)).not.toContain('token')
  })

  it('reads the warning envelope and reuses a key for the same action', () => {
    const warning = new ExpensesApiError(409, 'Confirm the backdated expense warning before continuing.', {
      status: 409,
      message: 'Confirm the backdated expense warning before continuing.',
      data: { confirmation_required: true },
    })
    expect(expenseConfirmationRequired(warning)).toBe(true)
    expect(expenseConfirmationRequired(new ExpensesApiError(409, 'clash', { message: 'clash' }))).toBe(false)

    const first = sameExpenseAttempt(null, 'post:9:open', () => 'key-a')
    const retry = sameExpenseAttempt(first, 'post:9:open', () => 'key-b')
    const confirmed = sameExpenseAttempt(first, 'post:9:confirm', () => 'key-c')
    expect(retry).toBe(first)
    expect(confirmed.key).toBe('key-c')
  })
})
