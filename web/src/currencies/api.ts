import { clientFor } from '@/auth/clients'

/**
 * Staff currency settings.
 *
 * GET  /api/lineledger/companies/{slug}/currencies
 * POST /api/lineledger/companies/{slug}/currencies          (existing enable)
 * POST /api/lineledger/companies/{slug}/currencies/rates    (manual rate)
 *
 * Rates stay decimal text. Base is the foreign currency and quote is the
 * company home currency: home units per 1 foreign unit on rate_date.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface CurrencyCodeView {
  code: string
  name: string
  label: string
}

export interface MappedCurrencyAccount {
  id: number
  code: string
  name: string
}

export interface EnabledCurrency {
  id: string
  currency_code: string
  name: string
  is_home: boolean
  is_active: boolean
  ar_account?: MappedCurrencyAccount
  ap_account?: MappedCurrencyAccount
  gain_loss_account?: MappedCurrencyAccount
}

export interface StoredExchangeRate {
  id: string
  shared: boolean
  base_code: string
  quote_code: string
  rate: string
  rate_date: string
  source: string
  provider?: string
}

export interface CurrencyRevaluation {
  id: number
  as_of_date: string
  rate_snapshot: Record<string, string>
  journal_entry_id: number
  journal_entry_no: string
  reversal_entry_id: number
}

export interface CompanyCurrencySettings {
  home_currency: CurrencyCodeView
  home_selectable: boolean
  available: CurrencyCodeView[]
  currencies: EnabledCurrency[]
  rates: StoredExchangeRate[]
  revaluations: CurrencyRevaluation[]
}

export interface ManualRateInput {
  currency_code: string
  rate: string
  rate_date: string
}

export interface SavedExchangeRate {
  id: string
  company_id: string
  base_code: string
  quote_code: string
  rate: string
  rate_date: string
  source: string
  provider?: string
}

export interface CurrencySettingsApi {
  getSettings(slug: string): Promise<CompanyCurrencySettings>
  enableCurrency(slug: string, currencyCode: string): Promise<{ currency_code: string }>
  deactivateCurrency(slug: string, currencyRowID: string): Promise<{ currency_code: string; is_active: boolean }>
  saveManualRate(slug: string, input: ManualRateInput): Promise<SavedExchangeRate>
  runRevaluation(slug: string, asOfDate: string): Promise<CurrencyRevaluation | null>
}

export interface CurrencySettingsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class CurrencySettingsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'CurrencySettingsApiError'
    this.status = status
    this.payload = payload
  }
}

function companyCurrencies(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/currencies`
}

export function createCurrencySettingsApi(options: CurrencySettingsApiOptions = {}): CurrencySettingsApi {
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
    if (body !== undefined && body !== null) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new CurrencySettingsApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new CurrencySettingsApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  return {
    getSettings(slug) {
      return request<CompanyCurrencySettings>(companyCurrencies(slug))
    },
    enableCurrency(slug, currencyCode) {
      return request(companyCurrencies(slug), {
        method: 'POST',
        body: { currency_code: currencyCode } as unknown as BodyInit,
      })
    },
    deactivateCurrency(slug, currencyRowID) {
      return request(companyCurrencies(slug) + '/' + encodeURIComponent(currencyRowID) + '/deactivate', {
        method: 'POST',
      })
    },
    async runRevaluation(slug, asOfDate) {
      const response = await request<CurrencyRevaluation | null>(companyCurrencies(slug) + '/revaluations', {
        method: 'POST',
        body: { as_of_date: asOfDate, rate_overrides: {} } as unknown as BodyInit,
      })
      return response ?? null
    },
    saveManualRate(slug, input) {
      return request(companyCurrencies(slug) + '/rates', {
        method: 'POST',
        body: {
          currency_code: input.currency_code,
          rate: input.rate,
          rate_date: input.rate_date,
        } as unknown as BodyInit,
      })
    },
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
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  return `Currency settings request failed (${status}).`
}

export const currencySettingsApi: CurrencySettingsApi = createCurrencySettingsApi()
