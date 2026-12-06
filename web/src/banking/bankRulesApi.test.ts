import { describe, expect, it, vi } from 'vitest'
import type { AccountSummary } from '@/accounting/api'
import {
  bankRuleFieldMessage,
  createBankRulesApi,
  isBankRuleCategory,
  type BankRule,
} from './bankRulesApi'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function account(partial: Partial<AccountSummary> & Pick<AccountSummary, 'type' | 'subtype'>): AccountSummary {
  return {
    id: 1,
    parent_id: 0,
    code: '1000',
    name: 'Account',
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
    ...partial,
  }
}

const saved: BankRule = {
  id: 4,
  name: 'Hydro',
  match_type: 'contains',
  match_pattern: 'hydro',
  action_account_id: 7,
  action_contact_id: null,
  priority: 0,
  is_active: true,
}

describe('isBankRuleCategory', () => {
  it('keeps active categories a statement line can be recorded against', () => {
    expect(isBankRuleCategory(account({ type: 'expense', subtype: 'expense' }))).toBe(true)
    expect(isBankRuleCategory(account({ type: 'asset', subtype: 'bank' }))).toBe(true)
    expect(isBankRuleCategory(account({ type: 'liability', subtype: 'credit_card' }))).toBe(true)
    expect(isBankRuleCategory(account({ type: 'income', subtype: 'income' }))).toBe(true)
    expect(isBankRuleCategory(account({ type: 'asset', subtype: 'accounts_receivable' }))).toBe(false)
    expect(isBankRuleCategory(account({ type: 'liability', subtype: 'accounts_payable' }))).toBe(false)
    expect(isBankRuleCategory(account({ type: 'asset', subtype: 'undeposited_funds' }))).toBe(false)
    expect(isBankRuleCategory(account({ type: 'equity', subtype: 'equity' }))).toBe(false)
    expect(isBankRuleCategory(account({ type: 'expense', subtype: 'expense', active: false }))).toBe(false)
  })
})

describe('bankRuleFieldMessage', () => {
  it('joins field messages from the rules API', () => {
    expect(
      bankRuleFieldMessage({
        message: 'Check the rule fields.',
        data: { rule: ['This description is too short to build a rule from.'] },
      }),
    ).toBe('This description is too short to build a rule from.')
    expect(bankRuleFieldMessage({ message: 'nope' })).toBe('')
  })
})

describe('createBankRulesApi', () => {
  it('lists, saves, and deletes rules with the staff bearer token', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      if (method === 'DELETE') {
        return new Response(null, { status: 204 })
      }
      if (method === 'POST' && url.endsWith('/from-statement-line')) {
        return jsonResponse({ ...saved, match_type: 'merchant_key' }, 200)
      }
      if (method === 'POST') {
        return jsonResponse(saved, 201)
      }
      if (method === 'PUT') {
        return jsonResponse({ ...saved, name: 'Hydro updated' })
      }
      if (url.endsWith('/bank-rules/4')) {
        return jsonResponse(saved)
      }
      return jsonResponse([saved])
    })
    const api = createBankRulesApi({ fetchImpl, token: () => 'staff-token' })
    const payload = {
      name: 'Hydro',
      match_type: 'contains' as const,
      match_pattern: 'hydro',
      action_account_id: 7,
      action_contact_id: 0,
      priority: 2,
      is_active: true,
    }

    await expect(api.list('acme co')).resolves.toEqual([saved])
    const listHeaders = fetchImpl.mock.calls[0]?.[1]?.headers as Headers
    expect(fetchImpl.mock.calls[0]?.[0]).toBe('/api/lineledger/companies/acme%20co/bank-rules')
    expect(listHeaders.get('Authorization')).toBe('Bearer staff-token')
    expect(listHeaders.get('Accept')).toBe('application/json')

    fetchImpl.mockResolvedValueOnce(jsonResponse(null))
    await expect(api.list('acme co')).resolves.toEqual([])

    await expect(api.get('acme co', 4)).resolves.toEqual(saved)
    await expect(api.create('acme co', payload)).resolves.toMatchObject({ id: 4 })
    const createInit = fetchImpl.mock.calls.at(-1)?.[1]
    expect(createInit?.method).toBe('POST')
    expect(JSON.parse(String(createInit?.body))).toEqual(payload)
    expect((createInit?.headers as Headers).get('Content-Type')).toBe('application/json')

    await api.update('acme co', 4, { ...payload, name: 'Hydro updated', is_active: false })
    expect(fetchImpl.mock.calls.at(-1)?.[0]).toBe('/api/lineledger/companies/acme%20co/bank-rules/4')
    expect(fetchImpl.mock.calls.at(-1)?.[1]?.method).toBe('PUT')

    await api.remove('acme co', 4)
    expect(fetchImpl.mock.calls.at(-1)?.[1]?.method).toBe('DELETE')

    await api.createFromStatementLine('acme co', {
      statement_line_id: 9,
      action_account_id: 7,
      action_contact_id: 3,
    })
    const fromLine = fetchImpl.mock.calls.at(-1)
    expect(fromLine?.[0]).toBe('/api/lineledger/companies/acme%20co/bank-rules/from-statement-line')
    expect(JSON.parse(String(fromLine?.[1]?.body))).toEqual({
      statement_line_id: 9,
      action_account_id: 7,
      action_contact_id: 3,
    })
  })

  it('surfaces field errors and network failures', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () =>
      jsonResponse(
        { status: 422, message: 'Check the rule fields.', data: { name: ['The name field is required.'] } },
        422,
      ),
    )
    const api = createBankRulesApi({ fetchImpl, token: () => null })
    await expect(
      api.create('acme', {
        name: '',
        match_type: 'regex',
        match_pattern: '(?=x)',
        action_account_id: 1,
        action_contact_id: 0,
        priority: 0,
        is_active: true,
      }),
    ).rejects.toMatchObject({
      status: 422,
      message: 'The name field is required.',
    })

    const offline = createBankRulesApi({
      fetchImpl: vi.fn(async () => {
        throw new Error('offline')
      }),
    })
    await expect(offline.list('acme')).rejects.toMatchObject({ status: 0, message: 'network' })
  })
})
