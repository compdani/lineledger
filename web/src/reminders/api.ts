import { clientFor } from '@/auth/clients'

/**
 * Staff payment-reminder worklist. Mirrors internal/web/reminders.go: the list
 * uses the same active reminder tiers and durable outbox history as the
 * scheduled dunning run, and "send now" only enqueues the existing reminder
 * email intent.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/reminders`
}

export class RemindersApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly payload?: unknown,
  ) {
    super(message)
    this.name = 'RemindersApiError'
  }
}

export interface ReminderItem {
  invoice_id: number
  invoice_no: string
  contact_id: number
  contact_name: string
  email: string
  reminder_emails_enabled: boolean
  due_date: string
  balance_cents: number
  days_overdue: number
  tier_id: string
  tier_offset_days: number
  subject: string
  body: string
  last_reminder_at?: string
}

export interface ReminderList {
  as_of: string
  currency_code: string
  show_opted_out: boolean
  items: ReminderItem[]
}

export interface SendReminderResult {
  invoice_id: number
  tier_id: string
  queued: boolean
  reason: string
}

export interface RemindersApi {
  list(company: string, showOptedOut: boolean, signal?: AbortSignal): Promise<ReminderList>
  send(company: string, invoiceId: number): Promise<SendReminderResult>
  snooze(company: string, invoiceId: number): Promise<void>
  disableContact(company: string, contactId: number): Promise<void>
}

export function createRemindersApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): RemindersApi {
  async function request(method: string, path: string, signal?: AbortSignal): Promise<Response> {
    const headers = new Headers({ Accept: 'application/json' })
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    let response: Response
    try {
      response = await fetchImpl(path, { method, headers, signal })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new RemindersApiError(0, 'Could not reach Juniper Tally.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      const message = payload && typeof payload === 'object' && 'message' in payload
        ? String((payload as { message?: unknown }).message ?? '')
        : ''
      throw new RemindersApiError(response.status, message || 'The reminder request failed.', payload)
    }
    return response
  }

  async function json<T>(method: string, path: string, signal?: AbortSignal): Promise<T> {
    return (await request(method, path, signal)).json() as Promise<T>
  }

  return {
    list: (company, showOptedOut, signal) =>
      json<ReminderList>(
        'GET',
        `${companyBase(company)}?show_opted_out=${showOptedOut ? 'true' : 'false'}`,
        signal,
      ),
    send: (company, invoiceId) =>
      json<SendReminderResult>('POST', `${companyBase(company)}/${encodeURIComponent(String(invoiceId))}/send`),
    snooze: async (company, invoiceId) => {
      await request('POST', `${companyBase(company)}/${encodeURIComponent(String(invoiceId))}/snooze`)
    },
    disableContact: async (company, contactId) => {
      await request('POST', `${companyBase(company)}/contacts/${encodeURIComponent(String(contactId))}/disable`)
    },
  }
}

export const remindersApi = createRemindersApi()

export function reminderMessage(error: unknown): string {
  if (error instanceof RemindersApiError) {
    return error.message || 'The reminder request failed.'
  }
  return error instanceof Error && error.message ? error.message : 'The reminder request failed.'
}
