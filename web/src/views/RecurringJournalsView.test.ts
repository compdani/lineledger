// @vitest-environment happy-dom
import { chooseCombo, comboValue } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary, JournalDetail } from '@/accounting/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { JournalTemplatesApi } from '@/journalTemplates/api'
import {
  RecurringApiError,
  type RecurringApi,
  type RecurringJournal,
} from '@/recurring/api'
import RecurringJournalsView from './RecurringJournalsView.vue'

function fakeLocks(): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v'.repeat(20),
      noun: 'recurring journal schedule',
    })),
    heartbeat: vi.fn(async () => ({ status: 'held' })),
    release: vi.fn(async () => undefined),
  }
}

afterEach(() => {
  vi.clearAllMocks()
})

function journal(overrides: Partial<RecurringJournal> = {}): RecurringJournal {
  return {
    id: 'rj-1',
    record_id: 'rec-rj-1',
    name: 'Monthly depreciation',
    memo: 'Depreciation',
    frequency: 'monthly',
    day_anchor: 'day_of_month',
    day_of_month: 1,
    start_date: '2026-01-01',
    end_type: 'never',
    end_date: '',
    max_occurrences: 0,
    is_active: true,
    lines: [
      { account_id: 1, debit_cents: 120000, credit_cents: 0, memo: 'Depreciation' },
      { account_id: 2, debit_cents: 0, credit_cents: 120000, memo: '' },
    ],
    next_run_date: '2026-12-01',
    occurrences_generated: 3,
    last_generated_at: '2026-11-01',
    paused_reason: '',
    updated: '2026-11-01 00:00:00.000Z',
    ...overrides,
  }
}

function account(id: number, code: string, name: string): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type: 'expense',
    subtype: 'expense',
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01',
  }
}

function makeFake(record = journal()) {
  const listJournals = vi.fn(async (_slug: string, page = 1) => ({
    items: [record],
    meta: { page, per_page: 25, total: 1, total_pages: 1 },
  }))
  const getJournal = vi.fn(async () => record)
  const createJournal = vi.fn(async (_slug: string, input: Partial<RecurringJournal>) => ({
    ...record,
    ...input,
    id: 'rj-new',
  }))
  const updateJournal = vi.fn(
    async (_slug: string, _id: string, input: Partial<RecurringJournal>) => ({
      ...record,
      ...input,
      updated: '2026-12-02 00:00:00.000Z',
    }),
  )
  const removeJournal = vi.fn(async () => undefined)
  const pauseJournal = vi.fn(async (_slug: string, _id: string, _lease?: unknown) => ({
    ...record,
    is_active: false,
  }))
  const resumeJournal = vi.fn(async (_slug: string, _id: string, _lease?: unknown) => ({
    ...record,
    is_active: true,
    paused_reason: '',
  }))
  const generatedEntries = [
    { id: 31, entry_no: 'JE-000031', entry_date: '2026-11-01', status: 'posted' as const },
  ]
  const listGeneratedJournal = vi.fn(async () => ({ items: generatedEntries }))
  const generateJournal = vi.fn(async () => ({
    generated: { id: 32, period: '2026-12-01', posted: false },
    schedule: { ...record, occurrences_generated: record.occurrences_generated + 1 },
  }))
  const api = {
    listJournals,
    getJournal,
    createJournal,
    updateJournal,
    removeJournal,
    pauseJournal,
    resumeJournal,
    listGeneratedJournal,
    generateJournal,
  } as unknown as RecurringApi
  const journalDetail: JournalDetail = {
    id: 44,
    entry_no: 'JE-000044',
    date: '2026-11-15',
    memo: 'November rent',
    revision: 1,
    posted: false,
    voided: false,
    lines: [
      { id: 1, account_id: 3, debit_cents: 10000, credit_cents: 0, memo: 'Rent', contact_id: 7 },
      { id: 2, account_id: 1, debit_cents: 0, credit_cents: 10000, memo: '' },
    ],
  }
  const journalApi = { getJournal: vi.fn(async () => journalDetail) }
  const contacts = {
    listContacts: vi.fn(async () => ({
      items: [
        { id: 7, display_name: 'Acme Customer', is_customer: true, is_vendor: false },
        { id: 8, display_name: 'Paper Vendor', is_customer: false, is_vendor: true },
      ],
      next_after: null,
    })),
  }
  return {
    api,
    journalApi,
    contacts,
    journalDetail,
    record,
    listJournals,
    getJournal,
    createJournal,
    updateJournal,
    removeJournal,
    pauseJournal,
    resumeJournal,
    listGeneratedJournal,
    generateJournal,
    generatedEntries,
  }
}

async function mountAt(path: string, fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/recurring-journal', name: 'recurring-journal', component: RecurringJournalsView },
      {
        path: '/:company/recurring-journal/create',
        name: 'recurring-journal-create',
        component: RecurringJournalsView,
      },
      {
        path: '/:company/recurring-journal/:id/edit',
        name: 'recurring-journal-edit',
        component: RecurringJournalsView,
      },
      {
        path: '/:company/recurring-journal/:id',
        name: 'recurring-journal-show',
        component: RecurringJournalsView,
      },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(RecurringJournalsView, {
    props: {
      references: { get: async (_slug, kind) => ({ kind, items: [] }) },
      api: fake.api,
      locks: fakeLocks(),
      accountsApi: {
        listAllAccounts: async () => [
          account(1, '6000', 'Depreciation expense'),
          account(2, '1500', 'Accumulated depreciation'),
          { ...account(3, '1100', 'Accounts receivable'), subtype: 'accounts_receivable' },
          { ...account(4, '2000', 'Accounts payable'), subtype: 'accounts_payable' },
        ],
      },
      journalApi: fake.journalApi as never,
      contacts: fake.contacts as never,
      templatesApi: {
        list: async () => ({
          items: [
            {
              id: 9,
              record_id: 'tpl-9',
              name: 'Monthly rent',
              is_active: true,
              line_count: 2,
              updated: '2026-01-01',
            },
          ],
        }),
        get: async () => ({
          id: 9,
          record_id: 'tpl-9',
          name: 'Monthly rent',
          is_active: true,
          line_count: 2,
          updated: '2026-01-01',
          lines: [
            { account_id: 1, debit_cents: 50000, credit_cents: 0, memo: 'Rent' },
            { account_id: 2, debit_cents: 0, credit_cents: 50000, memo: '' },
          ],
        }),
      } as unknown as Pick<JournalTemplatesApi, 'list' | 'get'>,
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('RecurringJournalsView', () => {
  it('lists schedules with frequency, next run, generated count and status', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal', fake)

    expect(fake.listJournals).toHaveBeenCalledWith('acme', 1)
    const row = wrapper.get('[data-testid="recurring-journal-row"]').text()
    expect(row).toContain('Monthly depreciation')
    expect(row).toContain('Monthly')
    expect(row).toContain('2026-12-01')
    expect(row).toContain('3')
    expect(row).toContain('Active')
  })

  it('creates a schedule from the form and copies a journal template', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/create', fake)

    await wrapper.get('[data-testid="recurring-journal-template"]').setValue('9')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>('[data-testid="recurring-journal-name"]').element.value).toBe(
      'Monthly rent',
    )
    expect(
      wrapper.get<HTMLInputElement>('[data-testid="recurring-journal-debit-0"]').element.value,
    ).toBe('500.00')

    await wrapper.get('[data-testid="recurring-journal-name"]').setValue('Monthly rent')
    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createJournal).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        name: 'Monthly rent',
        frequency: 'monthly',
        start_date: expect.any(String),
        lines: [
          { account_id: 1, debit_cents: 50000, credit_cents: 0, memo: 'Rent' },
          { account_id: 2, debit_cents: 0, credit_cents: 50000, memo: '' },
        ],
      }),
    )
  })

  it('loads an existing schedule for edit and saves with expected_updated', async () => {
    const fake = makeFake()
    // The lease registry has no recurring-journal resource, so the editor
    // relies on the projection's updated token instead of taking a lease.
    const { wrapper } = await mountAt('/acme/recurring-journal/rj-1/edit', fake)

    expect(fake.getJournal).toHaveBeenCalledWith('acme', 'rj-1')
    expect(wrapper.get<HTMLInputElement>('[data-testid="recurring-journal-name"]').element.value).toBe(
      'Monthly depreciation',
    )

    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateJournal).toHaveBeenCalledWith(
      'acme',
      'rj-1',
      expect.objectContaining({
        name: 'Monthly depreciation',
        expected_updated: '2026-11-01 00:00:00.000Z',
      }),
      expect.objectContaining({ token: 't'.repeat(40), version: 'v'.repeat(20) }),
    )
  })

  it('shows the stored customer when editing an AR schedule', async () => {
    const fake = makeFake(
      journal({
        lines: [
          { account_id: 3, debit_cents: 10000, credit_cents: 0, memo: 'Rent', contact_id: 7 },
          { account_id: 1, debit_cents: 0, credit_cents: 10000, memo: '' },
        ],
      }),
    )
    const { wrapper } = await mountAt('/acme/recurring-journal/rj-1/edit', fake)
    expect(
      comboValue(wrapper.get('[data-testid="recurring-journal-contact-0"]')),
    ).toBe('7')
  })

  it('pauses and resumes a schedule from the show screen without resubmitting the template', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/rj-1', fake)

    await wrapper.get('[data-testid="recurring-journal-pause"]').trigger('click')
    await flushPromises()
    expect(fake.pauseJournal).toHaveBeenCalledWith(
      'acme',
      'rj-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
    expect(fake.updateJournal).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="recurring-journal-resume"]').trigger('click')
    await flushPromises()
    expect(fake.resumeJournal).toHaveBeenCalledWith(
      'acme',
      'rj-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
  })

  it('lists generated entries and generates one now', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/rj-1', fake)

    expect(fake.listGeneratedJournal).toHaveBeenCalledWith('acme', 'rj-1')
    expect(wrapper.get('[data-testid="recurring-journal-generated"]').text()).toContain(
      'JE-000031',
    )

    await wrapper.get('[data-testid="recurring-journal-generate"]').trigger('click')
    await flushPromises()
    expect(fake.generateJournal).toHaveBeenCalledWith(
      'acme',
      'rj-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
    expect(wrapper.get('[data-testid="recurring-journal-generated"]').text()).toContain(
      'JE-000031',
    )
  })

  it('requires and sends the customer on an AR line', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/create', fake)

    await wrapper.get('[data-testid="recurring-journal-name"]').setValue('Monthly rent')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-0"]'), 3)
    await wrapper.get('[data-testid="recurring-journal-debit-0"]').setValue('100.00')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-1"]'), 1)
    await wrapper.get('[data-testid="recurring-journal-credit-1"]').setValue('100.00')
    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('Select a customer or vendor')
    expect(fake.createJournal).not.toHaveBeenCalled()

    await chooseCombo(wrapper.get('[data-testid="recurring-journal-contact-0"]'), 7)
    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createJournal).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        lines: [
          expect.objectContaining({ account_id: 3, contact_id: 7 }),
          expect.objectContaining({ account_id: 1 }),
        ],
      }),
    )
  })

  it('memorizes an entry through ?from, keeping its memo, lines and AR customer', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/create?from=44', fake)

    expect(fake.journalApi.getJournal).toHaveBeenCalledWith('acme', 44)
    expect(wrapper.get<HTMLInputElement>('[data-testid="recurring-journal-name"]').element.value).toBe(
      'November rent',
    )
    expect(
      comboValue(wrapper.get('[data-testid="recurring-journal-contact-0"]')),
    ).toBe('7')

    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createJournal).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        name: 'November rent',
        memo: 'November rent',
        lines: [
          expect.objectContaining({ account_id: 3, debit_cents: 10000, contact_id: 7 }),
          expect.objectContaining({ account_id: 1, credit_cents: 10000 }),
        ],
      }),
    )
  })

  it('shows a validation message when the template does not balance', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring-journal/create', fake)

    await wrapper.get('[data-testid="recurring-journal-name"]').setValue('Unbalanced')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-0"]'), 1)
    await wrapper.get('[data-testid="recurring-journal-debit-0"]').setValue('10.00')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-1"]'), 2)
    await wrapper.get('[data-testid="recurring-journal-credit-1"]').setValue('9.00')
    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('must balance')
    expect(fake.createJournal).not.toHaveBeenCalled()
  })

  it('shows the server message when the API refuses a save', async () => {
    const fake = makeFake()
    fake.createJournal.mockRejectedValueOnce(
      new RecurringApiError(422, 'Select a valid account for every journal line.'),
    )
    const { wrapper } = await mountAt('/acme/recurring-journal/create', fake)

    await wrapper.get('[data-testid="recurring-journal-name"]').setValue('Rent')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-0"]'), 1)
    await wrapper.get('[data-testid="recurring-journal-debit-0"]').setValue('10.00')
    await chooseCombo(wrapper.get('[data-testid="recurring-journal-account-1"]'), 2)
    await wrapper.get('[data-testid="recurring-journal-credit-1"]').setValue('10.00')
    await wrapper.get('[data-testid="recurring-journal-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain(
      'Select a valid account for every journal line.',
    )
  })

  it('removes the chosen line', async () => {
    const { wrapper } = await mountAt('/acme/recurring-journal/rj-1/edit', makeFake())
    const before = wrapper.findAll('[data-testid^="recurring-journal-debit-"]').map((input) => (input.element as HTMLInputElement).value)
    await wrapper.get('[data-testid="recurring-journal-remove-0"]').trigger('click')
    const after = wrapper.findAll('[data-testid^="recurring-journal-debit-"]').map((input) => (input.element as HTMLInputElement).value)
    expect(after).toEqual(before.slice(1))
  })
})
