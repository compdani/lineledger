import type { AccountSummary } from '@/accounting/api'
import { clientFor } from '@/auth/clients'
import type { ContactRecord } from '@/contacts/api'

/**
 * Staff bank-rule API.
 *
 * Mirrors internal/web/bank_rules.go. Saving a rule or creating one from a
 * staged statement line never posts a journal entry. A contact id of 0 clears
 * the payee. Match status on the statement line stays with the matcher.
 */

const API_PREFIX = '/api/lineledger/companies'

function rulesBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/bank-rules`
}

export const BANK_RULE_MATCH_TYPES = [
  'contains',
  'starts_with',
  'equals',
  'regex',
  'merchant_key',
] as const

export type BankRuleMatchType = (typeof BANK_RULE_MATCH_TYPES)[number]

export interface BankRule {
  id: number
  name: string
  match_type: BankRuleMatchType | (string & {})
  match_pattern: string
  action_account_id: number
  action_contact_id: number | null
  priority: number
  is_active: boolean
}

export interface BankRuleSavePayload {
  name: string
  match_type: BankRuleMatchType
  match_pattern: string
  action_account_id: number
  action_contact_id: number
  priority: number
  is_active: boolean
}

export interface BankRuleFromLinePayload {
  statement_line_id: number
  action_account_id: number
  action_contact_id: number
}

export type BankRuleAccountOption = Pick<AccountSummary, 'id' | 'code' | 'name' | 'type' | 'subtype' | 'active'>
export type BankRuleContactOption = Pick<ContactRecord, 'id' | 'display_name' | 'is_vendor' | 'active'> & {
  default_tax_code_id?: number | null
}

export interface BankRulePurchaseTaxCodeOption {
  id: number
  code: string
  name: string
  rate: string
  is_recoverable: boolean
}

export interface BankRuleOptions {
  accounts: BankRuleAccountOption[]
  contacts: BankRuleContactOption[]
  purchase_tax_codes?: BankRulePurchaseTaxCodeOption[]
}

export interface BankRulesApi {
  listOptions(slug: string): Promise<BankRuleOptions>
  list(slug: string): Promise<BankRule[]>
  get(slug: string, id: number): Promise<BankRule>
  create(slug: string, payload: BankRuleSavePayload): Promise<BankRule>
  update(slug: string, id: number, payload: BankRuleSavePayload): Promise<BankRule>
  remove(slug: string, id: number): Promise<void>
  createFromStatementLine(slug: string, payload: BankRuleFromLinePayload): Promise<BankRule>
}

export interface BankRulesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class BankRulesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'BankRulesApiError'
    this.status = status
    this.payload = payload
  }
}

/** Active asset, liability, income, or expense accounts a statement line can use. */
export function isBankRuleCategory(account: BankRuleAccountOption): boolean {
  if (!account.active) {
    return false
  }
  if (
    account.type !== 'asset' &&
    account.type !== 'liability' &&
    account.type !== 'income' &&
    account.type !== 'expense'
  ) {
    return false
  }
  return (
    account.subtype !== 'accounts_receivable' &&
    account.subtype !== 'accounts_payable' &&
    account.subtype !== 'undeposited_funds'
  )
}

export function bankRuleFieldMessage(payload: unknown): string {
  if (!payload || typeof payload !== 'object' || !('data' in payload)) {
    return ''
  }
  const data = (payload as { data?: unknown }).data
  if (!data || typeof data !== 'object') {
    return ''
  }
  const parts: string[] = []
  for (const value of Object.values(data as Record<string, unknown>)) {
    if (!Array.isArray(value)) {
      continue
    }
    for (const item of value) {
      if (typeof item === 'string' && item.trim()) {
        parts.push(item)
      }
    }
  }
  return parts.join(' ')
}

export function createBankRulesApi(options: BankRulesApiOptions = {}): BankRulesApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }

    let body = init.body
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }

    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new BankRulesApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new BankRulesApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown): Promise<T> {
    return request<T>(path, {
      method,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function itemPath(slug: string, id: number): string {
    return `${rulesBase(slug)}/${encodeURIComponent(String(id))}`
  }

  return {
    listOptions(slug) {
      return request<BankRuleOptions>(`${rulesBase(slug)}/options`)
    },

    async list(slug) {
      const rows = await request<BankRule[] | null>(rulesBase(slug))
      return Array.isArray(rows) ? rows.map(normalizeRule) : []
    },

    async get(slug, id) {
      return normalizeRule(await request<BankRule>(itemPath(slug, id)))
    },

    async create(slug, payload) {
      return normalizeRule(await json<BankRule>(rulesBase(slug), 'POST', payload))
    },

    async update(slug, id, payload) {
      return normalizeRule(await json<BankRule>(itemPath(slug, id), 'PUT', payload))
    },

    async remove(slug, id) {
      await request<null>(itemPath(slug, id), { method: 'DELETE' })
    },

    async createFromStatementLine(slug, payload) {
      return normalizeRule(
        await json<BankRule>(`${rulesBase(slug)}/from-statement-line`, 'POST', payload),
      )
    },
  }
}

function normalizeRule(rule: BankRule): BankRule {
  return {
    ...rule,
    action_contact_id: rule.action_contact_id ?? null,
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  const fields = bankRuleFieldMessage(payload)
  if (fields) {
    return fields
  }
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Bank rule request failed (${status}).`
}

export const bankRulesApi: BankRulesApi = createBankRulesApi()
