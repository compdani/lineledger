import { describe, expect, it, vi } from 'vitest'
import {
  BankReconciliationApiError,
  createBankReconciliationApi,
} from './reconciliationApi'

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('createBankReconciliationApi', () => {
  it('loads workspace with and without account_id and sends staff bearer token', async () => {
    const fetchImpl = vi.fn<typeof fetch>(async () => jsonResponse({ accounts: [], history: [] }))
    const api = createBankReconciliationApi({
      fetchImpl,
      token: () => 'staff-token',
    })

    await api.getWorkspace('acme-co')
    expect(fetchImpl).toHaveBeenCalledWith(
      '/api/lineledger/companies/acme-co/bank-reconciliations',
      expect.objectContaining({
        headers: expect.any(Headers),
      }),
    )
    const firstHeaders = fetchImpl.mock.calls[0]?.[1]?.headers as Headers
    expect(firstHeaders.get('Authorization')).toBe('Bearer staff-token')
    expect(firstHeaders.get('Accept')).toBe('application/json')

    await api.getWorkspace('acme-co', 42)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme-co/bank-reconciliations?account_id=42',
      expect.any(Object),
    )
  })

  it('calls detail, begin, updateDetails, replaceMarkedLines, toggleMark, complete, cancel, and undo endpoints', async () => {
    const fetchImpl = vi.fn(async () => jsonResponse({ id: 7 }))
    const api = createBankReconciliationApi({
      fetchImpl: fetchImpl as unknown as typeof fetch,
      token: () => 'tok',
    })

    await api.getDetail('acme', 7)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7',
      expect.any(Object),
    )

    await api.begin('acme', {
      account_id: 1,
      statement_date: '2026-01-31',
      ending_balance_cents: 12500,
      service_charge: { cents: 500, date: '2026-01-31', account_id: 9 },
    })
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({
          account_id: 1,
          statement_date: '2026-01-31',
          ending_balance_cents: 12500,
          service_charge: { cents: 500, date: '2026-01-31', account_id: 9 },
        }),
      }),
    )

    await api.updateDetails('acme', 7, {
      statement_date: '2026-01-31',
      beginning_balance_cents: 0,
      ending_balance_cents: 15000,
    })
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/details',
      expect.objectContaining({
        method: 'PUT',
        body: JSON.stringify({
          statement_date: '2026-01-31',
          beginning_balance_cents: 0,
          ending_balance_cents: 15000,
        }),
      }),
    )

    await api.replaceMarkedLines('acme', 7, [101, 102])
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/marked-lines',
      expect.objectContaining({
        method: 'PUT',
        body: JSON.stringify({ marked_line_ids: [101, 102] }),
      }),
    )

    await api.toggleMark('acme', 7, 101)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/actions/toggle-mark',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ line_id: 101 }),
      }),
    )

    await api.complete('acme', 7)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/actions/complete',
      expect.objectContaining({ method: 'POST' }),
    )

    await api.cancel('acme', 7)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/actions/cancel',
      expect.objectContaining({ method: 'POST' }),
    )

    await api.undo('acme', 7)
    expect(fetchImpl).toHaveBeenLastCalledWith(
      '/api/lineledger/companies/acme/bank-reconciliations/7/actions/undo',
      expect.objectContaining({ method: 'POST' }),
    )
  })

  it('throws BankReconciliationApiError on HTTP errors and network failures', async () => {
    const api422 = createBankReconciliationApi({
      fetchImpl: (async () =>
        jsonResponse(
          { message: 'The reconciliation is out of balance; adjust marked items until the difference is zero.' },
          422,
        )) as unknown as typeof fetch,
      token: () => 'tok',
    })

    await expect(api422.complete('acme', 7)).rejects.toMatchObject({
      name: 'BankReconciliationApiError',
      status: 422,
      message: 'The reconciliation is out of balance; adjust marked items until the difference is zero.',
    })

    const apiNet = createBankReconciliationApi({
      fetchImpl: (async () => {
        throw new TypeError('offline')
      }) as unknown as typeof fetch,
      token: () => 'tok',
    })

    await expect(apiNet.getWorkspace('acme')).rejects.toBeInstanceOf(BankReconciliationApiError)
    await expect(apiNet.getWorkspace('acme')).rejects.toMatchObject({ status: 0, message: 'network' })
  })
})
