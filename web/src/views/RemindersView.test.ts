// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { resetClients } from '@/auth/clients'
import { en } from '@/i18n/en'
import type { ReminderItem, ReminderList, RemindersApi } from '@/reminders/api'
import RemindersView from './RemindersView.vue'

afterEach(() => {
  vi.clearAllMocks()
  clearRememberedMe()
  resetClients()
})

function item(overrides: Partial<ReminderItem> = {}): ReminderItem {
  return {
    invoice_id: 51,
    invoice_no: 'INV-REMIND-1',
    contact_id: 41,
    contact_name: 'Reminder Customer',
    email: 'remind@example.test',
    reminder_emails_enabled: true,
    due_date: '2026-01-02',
    balance_cents: 25000,
    days_overdue: 330,
    tier_id: 'tier-14',
    tier_offset_days: 14,
    subject: 'Final notice: invoice INV-REMIND-1',
    body: 'Please pay.',
    ...overrides,
  }
}

function listOf(items: ReminderItem[], showOptedOut = false): ReminderList {
  return { as_of: '2026-11-28', currency_code: 'USD', show_opted_out: showOptedOut, items }
}

function makeFake(initial: ReminderItem[] = [item()]) {
  let current = initial
  const list = vi.fn(async (_company: string, showOptedOut: boolean) => {
    const visible = showOptedOut ? current : current.filter((row) => row.reminder_emails_enabled)
    return listOf(visible, showOptedOut)
  })
  const send = vi.fn(async (_company: string, id: number) => {
    current = current.filter((row) => row.invoice_id !== id)
    return { invoice_id: id, tier_id: 'tier-14', queued: true, reason: 'queued' }
  })
  const snooze = vi.fn(async (_company: string, id: number) => {
    current = current.filter((row) => row.invoice_id !== id)
  })
  const disableContact = vi.fn(async (_company: string, id: number) => {
    current = current.map((row) => (row.contact_id === id ? { ...row, reminder_emails_enabled: false } : row))
  })
  const api = { list, send, snooze, disableContact } as unknown as RemindersApi
  return { api, list, send, snooze, disableContact, setItems: (items: ReminderItem[]) => { current = items } }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  rememberMe({
    id: 'user-1',
    email: 'ada@example.test',
    name: 'Ada',
    locale: 'en',
    audience: 'staff',
    companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reminders', name: 'reminders', component: RemindersView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/reminders')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(RemindersView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

describe('RemindersView', () => {
  it('lists due reminders with the current tier and balance', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.list).toHaveBeenCalledWith('acme', false)
    const table = wrapper.get('[data-testid="reminders-table"]').text()
    expect(table).toContain('INV-REMIND-1')
    expect(table).toContain('Reminder Customer')
    expect(table).toContain('250.00')
    expect(table).toContain('Final notice: invoice INV-REMIND-1')
    expect(table).toContain('330 days overdue')
  })

  it('sends now and reloads the worklist', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="reminder-send"]').trigger('click')
    await flushPromises()

    expect(fake.send).toHaveBeenCalledWith('acme', 51)
    expect(wrapper.find('[data-testid="reminders-empty"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Reminder queued.')
  })

  it('skips an invoice and turns off a customer’s reminders', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="reminder-snooze"]').trigger('click')
    await flushPromises()
    expect(fake.snooze).toHaveBeenCalledWith('acme', 51)

    fake.setItems([item({ invoice_id: 52, contact_id: 42 })])
    await wrapper.get('[data-testid="reminders-show-opted-out"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-testid="reminder-mute"]').trigger('click')
    await flushPromises()
    expect(fake.disableContact).toHaveBeenCalledWith('acme', 42)
  })

  it('reveals opted-out customers only when toggled', async () => {
    const fake = makeFake([item(), item({ invoice_id: 52, invoice_no: 'INV-REMIND-2', contact_id: 42, reminder_emails_enabled: false })])
    const { wrapper } = await mountView(fake)

    expect(wrapper.findAll('[data-testid="reminder-row"]')).toHaveLength(1)
    expect(fake.list).toHaveBeenLastCalledWith('acme', false)

    await wrapper.get('[data-testid="reminders-show-opted-out"]').setValue(true)
    await flushPromises()
    expect(fake.list).toHaveBeenLastCalledWith('acme', true)
    expect(wrapper.findAll('[data-testid="reminder-row"]')).toHaveLength(2)
    expect(wrapper.get('[data-testid="reminder-opted-out"]').text()).toBe('Reminders off')
  })
})
