// @vitest-environment happy-dom
import { comboLabels, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import {
  ContactsApiError,
  type ContactMergeResult,
  type ContactRecord,
  type ContactSavePayload,
  type ContactsApi,
  type ListContactsOptions,
} from '@/contacts/api'
import type { CurrencySettingsApi } from '@/currencies/api'
import { en } from '@/i18n/en'
import ContactsView from './ContactsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function contact(
  id: number,
  displayName: string,
  overrides: Partial<ContactRecord> = {},
): ContactRecord {
  return {
    id,
    display_name: displayName,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: true,
    is_vendor: false,
    is_employee: false,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    active: true,
    currency_code: '',
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
    ...overrides,
  }
}

function savedFrom(id: number, payload: ContactSavePayload, updated = '2026-03-01 00:00:00.000Z'): ContactRecord {
  return {
    id,
    ...payload,
    created: '2026-01-01 00:00:00.000Z',
    updated,
  }
}

function makeFake(initial: ContactRecord[]) {
  let contacts = clone(initial)
  let nextId = 100

  function matching(opts: ListContactsOptions): ContactRecord[] {
    return contacts
      .filter((entry) => {
        if (opts.role === 'customer' && !entry.is_customer) return false
        if (opts.role === 'vendor' && !entry.is_vendor) return false
        if (opts.role === 'employee' && !entry.is_employee) return false
        if (opts.active !== undefined && entry.active !== opts.active) return false
        if (opts.q) {
          const needle = opts.q.toLowerCase()
          const haystack = `${entry.display_name} ${entry.company_name} ${entry.email}`.toLowerCase()
          if (!haystack.includes(needle)) return false
        }
        return true
      })
      .sort((a, b) => a.id - b.id)
  }

  const api: ContactsApi = {
    listContacts: vi.fn(async (_slug: string, opts: ListContactsOptions = {}) => {
      const perPage = opts.per_page ?? 50
      const pageNumber = opts.page ?? 1
      const remaining = matching(opts)
      const start = (pageNumber - 1) * perPage
      const items = remaining.slice(start, start + perPage)
      const totalPages = remaining.length === 0 ? 0 : Math.ceil(remaining.length / perPage)
      return {
        items: clone(items),
        next_after: null,
        meta: { page: pageNumber, per_page: perPage, total: remaining.length, total_pages: totalPages },
      }
    }),
    getContact: vi.fn(async (_slug: string, id: number) => {
      const found = contacts.find((entry) => entry.id === id)
      if (!found) {
        throw new ContactsApiError(404, 'missing')
      }
      return clone(found)
    }),
    createContact: vi.fn(async (_slug: string, payload: ContactSavePayload) => {
      const created = savedFrom(nextId++, payload)
      contacts = [...contacts, created]
      return clone(created)
    }),
    updateContact: vi.fn(
      async (_slug: string, id: number, payload: ContactSavePayload & { expected_updated: string }) => {
        const previous = contacts.find((entry) => entry.id === id)
        if (!previous) {
          throw new ContactsApiError(404, 'missing')
        }
        const saved = savedFrom(id, payload)
        contacts = contacts.map((entry) => (entry.id === id ? saved : entry))
        return clone(saved)
      },
    ),
    mergeContact: vi.fn(async (_slug: string, sourceId: number, targetId: number) => {
      const source = contacts.find((entry) => entry.id === sourceId)
      const target = contacts.find((entry) => entry.id === targetId)
      if (!source || !target || sourceId === targetId) {
        throw new ContactsApiError(400, 'invalid merge')
      }
      contacts = contacts.filter((entry) => entry.id !== sourceId)
      const result: ContactMergeResult = {
        source_id: sourceId,
        target: clone(target),
        moved_references: { journal_lines: 2, invoices: 1 },
      }
      return clone(result)
    }),
  }

  return { api, contacts: () => contacts }
}

function fakeCurrencyApi(): CurrencySettingsApi {
  return {
    getSettings: vi.fn(async () => ({
      home_currency: { code: 'CAD', name: 'Canadian dollar', label: 'CAD — Canadian dollar' },
      home_selectable: true,
      available: [
        { code: 'CAD', name: 'Canadian dollar', label: 'CAD — Canadian dollar' },
        { code: 'USD', name: 'US dollar', label: 'USD — US dollar' },
      ],
      currencies: [
        {
          id: 'usd',
          currency_code: 'USD',
          name: 'US dollar',
          is_home: false,
          is_active: true,
        },
      ],
      rates: [],
        revaluations: [],
    })),
    enableCurrency: vi.fn(async () => ({ currency_code: 'USD' })),
    deactivateCurrency: vi.fn(async () => ({ currency_code: 'USD', is_active: false })),
    runRevaluation: vi.fn(async () => null),
    saveManualRate: vi.fn(async () => ({
      id: 'rate-1',
      company_id: 'acme',
      base_code: 'USD',
      quote_code: 'CAD',
      rate: '1.35',
      rate_date: '2026-01-01',
      source: 'manual',
    })),
  }
}

async function mountView(api: ContactsApi, initialRole?: 'customer') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/contacts', name: 'contacts', component: ContactsView }],
  })
  await router.push('/acme/contacts')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ContactsView, {
    props: { api, initialRole, currencyApi: fakeCurrencyApi(),
      ...(initialRole ? { referenceApi: { get: vi.fn().mockResolvedValue({ items: [] }) } } : {}),
    },
    global: { plugins: [router, i18n], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

function lastListCall(api: ContactsApi): ListContactsOptions {
  const calls = vi.mocked(api.listContacts).mock.calls
  return calls[calls.length - 1][1] ?? {}
}

describe('ContactsView', () => {
  it('dismisses the contact form and clears an unsaved name', async () => {
    const { wrapper } = await mountView(makeFake([]).api, 'customer')
    const open = async () => {
      await wrapper.get('[data-testid="new-contact"]').trigger('click')
      await flushPromises()
    }
    await open()
    await wrapper.get('#contact-display-name').setValue('Unsaved customer')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('dialog').exists()).toBe(false)
    await open()
    expect((wrapper.get('#contact-display-name').element as HTMLInputElement).value).toBe('')
  })

  it('dismisses the customer portal panel', async () => {
    const { wrapper } = await mountView(makeFake([contact(1, 'Portal Customer')]).api)
    await wrapper.get('[data-testid="contact-row-1"] [data-testid="portal-contact"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('dialog').exists()).toBe(false)
    wrapper.unmount()
  })

  it('applies a debounced customer search without submitting the form', async () => {
    const fake = makeFake([contact(1, 'Garden Studio'), contact(2, 'Juniper Service')])
    const { wrapper } = await mountView(fake.api, 'customer')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      const search = wrapper.get('[data-testid="contact-search"]')
      await search.setValue('Garden')
      await vi.advanceTimersByTimeAsync(200)
      expect(lastListCall(fake.api).q).toBeUndefined()
      await search.setValue('Juniper')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      expect(lastListCall(fake.api).q).toBe('Juniper')
      expect(wrapper.find('[data-testid="contact-row-1"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="contact-row-2"]').exists()).toBe(true)
    } finally {
      vi.useRealTimers()
      wrapper.unmount()
    }
  })
  it('lists contacts with role badges and filters by role and status', async () => {
    const fake = makeFake([
      contact(1, 'Acme Customer', {
        email: 'buyer@acme.test',
        phone: '555-0100',
        is_customer: true,
      }),
      contact(2, 'Parts Supplier', { is_customer: false, is_vendor: true, active: false }),
      contact(3, 'Payroll Person', { is_customer: false, is_employee: true }),
    ])
    const { wrapper } = await mountView(fake.api)

    let rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Acme Customer')
    expect(rows[0].text()).toContain('Customer')
    expect(rows[0].text()).toContain('buyer@acme.test')
    expect(rows[0].text()).toContain('555-0100')
    expect(rows[1].text()).toContain('Payroll Person')

    expect(lastListCall(fake.api).active).toBe(true)

    await wrapper.get('[data-testid="filter-role-vendor"]').trigger('click')
    await flushPromises()

    expect(lastListCall(fake.api).role).toBe('vendor')
    rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(0)

    await wrapper.get('[data-testid="active-filter"]').setValue('inactive')
    await flushPromises()

    expect(lastListCall(fake.api).role).toBe('vendor')
    expect(lastListCall(fake.api).active).toBe(false)
    rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('Parts Supplier')
    expect(rows[0].text()).toContain('Inactive')
  })

  it('searches by text and pages the directory', async () => {
    const many = Array.from({ length: 60 }, (_, index) =>
      contact(index + 1, index === 54 ? 'Special Person' : `Contact ${index + 1}`),
    )
    const fake = makeFake(many)
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.findAll('tbody tr')).toHaveLength(25)
    expect(wrapper.find('[data-testid="contacts-next"]').exists()).toBe(true)

    await wrapper.get('[data-testid="contacts-next"]').trigger('click')
    await flushPromises()

    expect(lastListCall(fake.api).page).toBe(2)
    expect(wrapper.findAll('tbody tr')).toHaveLength(25)

    await wrapper.get('[data-testid="contact-search"]').setValue('special')
    await wrapper.get('[data-testid="contact-search-form"]').trigger('submit')
    await flushPromises()

    expect(lastListCall(fake.api).q).toBe('special')
    expect(lastListCall(fake.api).page).toBe(1)
    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('Special Person')
  })

  it('validates required fields, then creates a contact with the exact payload', async () => {
    const fake = makeFake([contact(1, 'Existing Co')])
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="new-contact"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="contact-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="contact-form"]').text()).toContain('Enter a display name.')
    expect(fake.api.createContact).not.toHaveBeenCalled()

    await wrapper.get('#contact-display-name').setValue('Alice Example')
    await wrapper.get('[data-testid="contact-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="contact-form"]').text()).toContain('Choose at least one role.')
    expect(fake.api.createContact).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="contact-role-customer"]').setValue(true)
    await wrapper.get('#contact-company-name').setValue('Example Inc.')
    await wrapper.get('#contact-email').setValue('alice@example.test')
    await wrapper.get('#contact-billing-city').setValue('Montreal')
    await wrapper.get('#contact-shipping-country').setValue('Canada')
    await wrapper.get('#contact-notes').setValue('Net 30')
    await wrapper.get('[data-testid="contact-currency"]').setValue('USD')
    await wrapper.get('[data-testid="contact-active"]').setValue(false)
    await wrapper.get('[data-testid="contact-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createContact).toHaveBeenCalledWith('acme', {
      display_name: 'Alice Example',
      company_name: 'Example Inc.',
      first_name: '',
      last_name: '',
      job_title: '',
      email: 'alice@example.test',
      phone: '',
      mobile: '',
      account_no: '',
      locale: '',
      invoice_emails_enabled: false,
      reminder_emails_enabled: false,
      tax_number: '',
      is_customer: true,
      is_vendor: false,
      is_employee: false,
      billing_line1: '',
      billing_line2: '',
      billing_city: 'Montreal',
      billing_region: '',
      billing_postal_code: '',
      billing_country: '',
      shipping_line1: '',
      shipping_line2: '',
      shipping_city: '',
      shipping_region: '',
      shipping_postal_code: '',
      shipping_country: 'Canada',
      notes: 'Net 30',
      active: false,
      currency_code: 'USD',
      default_terms_id: 0,
      default_tax_code_id: 0,
      preferred_payment_method_id: 0,
      default_expense_account_id: 0,
      parent_id: 0,
    })
    expect(wrapper.text()).toContain('Contact Alice Example created.')
    expect(wrapper.find('[data-testid="contact-form"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Alice Example')
  })

  it('edits a contact with expected_updated and explains a 409 conflict', async () => {
    const fake = makeFake([
      contact(1, 'Acme Customer'),
      contact(2, 'Parts Supplier', {
        is_customer: false,
        is_vendor: true,
        updated: '2026-01-02 03:04:05.000Z',
      }),
    ])
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="contact-row-2"] [data-testid="edit-contact"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('#contact-display-name').element as HTMLInputElement).value).toBe(
      'Parts Supplier',
    )
    await wrapper.get('#contact-display-name').setValue('Parts Supplier Ltd.')
    await wrapper.get('[data-testid="contact-track-1099"]').setValue(true)
    await wrapper.get('[data-testid="contact-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.updateContact).toHaveBeenCalledWith(
      'acme',
      2,
      expect.objectContaining({
        expected_updated: '2026-01-02 03:04:05.000Z',
        display_name: 'Parts Supplier Ltd.',
        is_vendor: true,
        track_1099: true,
      }),
    )
    expect(wrapper.text()).toContain('Contact Parts Supplier Ltd. updated.')

    vi.mocked(fake.api.updateContact).mockRejectedValueOnce(
      new ContactsApiError(409, 'The contact changed. Reload it and try again.'),
    )
    await wrapper.get('[data-testid="contact-row-1"] [data-testid="edit-contact"]').trigger('click')
    await flushPromises()
    await wrapper.get('#contact-display-name').setValue('Acme Customer Renamed')
    await wrapper.get('[data-testid="contact-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[data-testid="contact-form"]').text()).toContain(
      'This contact changed since it was loaded',
    )
    expect(wrapper.find('[data-testid="contact-form"]').exists()).toBe(true)
  })

  it('merges a source contact into a chosen target and reports moved references', async () => {
    const fake = makeFake([
      contact(1, 'Duplicate Contact', { email: 'dupe@example.test' }),
      contact(2, 'Survivor Contact', { email: 'keep@example.test' }),
      contact(3, 'Unrelated Contact', { is_customer: false, is_vendor: true }),
    ])
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="contact-row-1"] [data-testid="merge-contact"]').trigger('click')
    await flushPromises()
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('[data-testid="merge-panel"]').exists()).toBe(false)
    expect(fake.api.mergeContact).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="contact-row-1"] [data-testid="merge-contact"]').trigger('click')
    await flushPromises()

    const panel = wrapper.get('[data-testid="merge-panel"]')
    expect(panel.text()).toContain('Merge Duplicate Contact into another contact.')
    const options = await comboLabels(panel.get('[data-testid="merge-target"]'))
    expect(options).toEqual([
      'Choose a contact',
      'Survivor Contact — keep@example.test',
      'Unrelated Contact',
    ])

    expect(wrapper.get('[data-testid="confirm-merge"]').attributes('disabled')).toBeDefined()
    await selectCombo(wrapper.get('[data-testid="merge-target"]'), '2')
    await wrapper.get('[data-testid="confirm-merge"]').trigger('click')
    await flushPromises()

    expect(fake.api.mergeContact).toHaveBeenCalledWith('acme', 1, 2)
    const summary = wrapper.get('[data-testid="merge-summary"]')
    expect(summary.text()).toContain('Merged into Survivor Contact.')
    expect(summary.text()).toContain('Moved records: 3.')
    expect(summary.text()).toContain('Journal lines')
    expect(summary.text()).toContain('Invoices')
    expect(wrapper.text()).toContain('Merged Duplicate Contact into Survivor Contact.')
    expect(wrapper.find('[data-testid="contact-row-1"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="contact-row-2"]').exists()).toBe(true)
  })
})
