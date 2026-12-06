import { describe, expect, it } from 'vitest'
import { createCurrencySettingsApi, CurrencySettingsApiError } from '@/currencies/api'

function jsonResponse(status: number, body: unknown): Response {
  const text = body === null ? '' : JSON.stringify(body)
  return new Response(text, { status, headers: { 'Content-Type': 'application/json' } })
}

describe('currency settings API client', () => {
  it('loads settings, enables a currency, and posts a manual rate as exact text', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCurrencySettingsApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (init?.method === 'POST' && String(input).endsWith('/rates')) {
          return jsonResponse(200, {
            id: 'rate-1',
            company_id: 'co',
            base_code: 'USD',
            quote_code: 'CAD',
            rate: '1.25000000',
            rate_date: '2026-11-27',
            source: 'manual',
          })
        }
        if (init?.method === 'POST') {
          return jsonResponse(200, { currency_code: 'EUR' })
        }
        return jsonResponse(200, {
          home_currency: { code: 'CAD', name: 'Canadian Dollar', label: 'CAD — Canadian Dollar' },
          home_selectable: true,
          available: [],
          currencies: [],
          rates: [],
        })
      },
    })

    const settings = await api.getSettings('juniper co')
    const enabled = await api.enableCurrency('juniper co', 'EUR')
    const saved = await api.saveManualRate('juniper co', {
      currency_code: 'USD',
      rate: '1.25000000',
      rate_date: '2026-11-27',
    })

    expect(settings.home_currency.code).toBe('CAD')
    expect(enabled.currency_code).toBe('EUR')
    expect(saved.rate).toBe('1.25000000')
    expect(saved.base_code).toBe('USD')
    expect(saved.quote_code).toBe('CAD')

    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/companies/juniper%20co/currencies')
    expect(calls[0].init?.method).toBeUndefined()
    expect(new Headers(calls[0].init?.headers).get('Authorization')).toBe('Bearer staff-token')
    expect(calls[1].url.endsWith('/currencies')).toBe(true)
    expect(calls[1].init?.method).toBe('POST')
    expect(calls[1].init?.body).toBe(JSON.stringify({ currency_code: 'EUR' }))
    expect(calls[2].url.endsWith('/currencies/rates')).toBe(true)
    expect(calls[2].init?.body).toBe(
      JSON.stringify({ currency_code: 'USD', rate: '1.25000000', rate_date: '2026-11-27' }),
    )
    expect(String(calls[2].init?.body)).not.toContain('home_currency')
  })

  it('surfaces the server message', async () => {
    const api = createCurrencySettingsApi({
      fetchImpl: async () => jsonResponse(400, { message: 'Enter an enabled foreign currency, a positive exchange rate, and a valid date.' }),
    })
    await expect(api.saveManualRate('acme', { currency_code: 'GBP', rate: '0', rate_date: '2026-11-27' })).rejects.toBeInstanceOf(
      CurrencySettingsApiError,
    )
  })
})
