import { clientFor } from '@/auth/clients'

export interface StripeStatus {
  configured: boolean
  account_id: string
  needs_attention: boolean
}

export async function stripeRequest<T>(audience: 'staff' | 'customer', path: string, method = 'GET', body?: object): Promise<T> {
  const token = clientFor(audience).authStore.token
  if (!token) throw new Error('Sign in to continue.')
  const response = await fetch(path, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json',
      ...(body ? { 'Content-Type': 'application/json' } : {}),
    },
    ...(body ? { body: JSON.stringify(body) } : {}),
  })
  if (response.status === 204) return undefined as T
  const payload = await response.json()
  if (!response.ok) throw new Error(typeof payload?.message === 'string' ? payload.message : 'Stripe request failed.')
  return payload as T
}
