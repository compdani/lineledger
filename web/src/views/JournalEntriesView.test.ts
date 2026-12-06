// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { createMemoryHistory, createRouter } from 'vue-router'
import {
  AccountingApiError,
  todayDateString,
  type AccountSummary,
  type AccountingApi,
  type JournalAction,
  type JournalDetail,
  type JournalSummary,
  type JournalWritePayload,
} from '@/accounting/api'
import { en } from '@/i18n/en'
import type { ReferenceListsApi } from '@/reference/api'
import JournalEntriesView from './JournalEntriesView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function account(id: number, code: string, name: string, type = 'asset'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype: type === 'income' ? 'income' : 'bank',
    normal_balance: type === 'income' ? 'credit' : 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function summary(id: number, overrides: Partial<JournalSummary> = {}): JournalSummary {
  return {
    id,
    entry_no: `JE-${String(id).padStart(6, '0')}`,
    date: '2026-02-01',
    memo: `Entry ${id}`,
    revision: 1,
    posted: false,
    voided: false,
    ...overrides,
  }
}

function detailFor(header: JournalSummary): JournalDetail {
  return {
    ...header,
    lines: [
      { id: header.id * 10 + 1, account_id: 1, debit_cents: 10000, credit_cents: 0, memo: 'Debit', tax_code_id: 0 },
      { id: header.id * 10 + 2, account_id: 2, debit_cents: 0, credit_cents: 10000, memo: 'Credit' },
    ],
  }
}

function makeFake() {
  let nextId = 100
  let journals: JournalSummary[] = [
    summary(10, { memo: 'Draft entry' }),
    summary(11, { memo: 'Posted entry', posted: true, revision: 2 }),
    summary(12, { memo: 'Voided entry', posted: true, voided: true, revision: 3 }),
    summary(13, { memo: 'Another draft' }),
  ]
  const details = new Map<number, JournalDetail>(
    journals.map((entry) => [entry.id, detailFor(entry)]),
  )

  const listJournals = vi.fn(async (_slug: string, opts?: { page?: number }) => {
    const page = opts?.page ?? 1
    if (page > 1) {
      return {
        items: clone(journals.slice(2)),
        meta: { page, per_page: 25, total: 4, total_pages: 2 },
      }
    }
    return {
      items: clone(journals.slice(0, 2)),
      meta: { page: 1, per_page: 25, total: 4, total_pages: 2 },
    }
  })

  const createJournal = vi.fn(async (_slug: string, payload: JournalWritePayload) => {
    const id = nextId++
    const header = summary(id, {
      entry_no: `JE-${String(id).padStart(6, '0')}`,
      date: payload.date,
      memo: payload.memo,
      revision: 1,
    })
    const detail: JournalDetail = {
      ...header,
      lines: payload.lines.map((line, index) => ({
        id: index + 1,
        account_id: line.account_id,
        debit_cents: line.debit_cents,
        credit_cents: line.credit_cents,
        memo: line.memo,
      })),
    }
    journals = [...journals, header]
    details.set(id, detail)
    return {
      entry_id: id,
      entry_no: header.entry_no,
      revision: 1,
      posted: false,
      reversal_id: 0,
      replayed: false,
    }
  })

  const api: AccountingApi = {
    listAccounts: vi.fn(async () => ({ items: [], next_after: null })),
    listAllAccounts: vi.fn(async () => [account(1, '1000', 'Cash'), account(2, '4000', 'Revenue', 'income')]),
    createAccount: vi.fn(async () => account(1, '1000', 'Cash')),
    updateAccount: vi.fn(async () => account(1, '1000', 'Cash')),
    mergeAccount: vi.fn(async () => ({ survivor: account(1, '1000', 'Cash'), loser_id: 2, moved: {} })),
    listJournals,
    getJournal: vi.fn(async (_slug: string, id: number) => {
      const detail = details.get(id)
      if (!detail) {
        throw new AccountingApiError(404, 'missing')
      }
      return clone(detail)
    }),
    createJournal,
    updateJournal: vi.fn(async (_slug: string, id: number, payload: JournalWritePayload & { revision: number }) => {
      const current = details.get(id)
      if (!current) {
        throw new AccountingApiError(404, 'missing')
      }
      const updated: JournalDetail = {
        ...current,
        date: payload.date,
        memo: payload.memo,
        revision: payload.revision + 1,
        lines: payload.lines.map((line, index) => ({
          id: index + 1,
          account_id: line.account_id,
          debit_cents: line.debit_cents,
          credit_cents: line.credit_cents,
          memo: line.memo,
        })),
      }
      details.set(id, updated)
      journals = journals.map((entry) =>
        entry.id === id
          ? { ...entry, date: updated.date, memo: updated.memo, revision: updated.revision }
          : entry,
      )
      return {
        entry_id: id,
        entry_no: updated.entry_no,
        revision: updated.revision,
        posted: updated.posted,
        reversal_id: 0,
        replayed: false,
      }
    }),
    runJournalAction: vi.fn(
      async (_slug: string, id: number, action: JournalAction) => {
        const current = details.get(id)
        if (!current) {
          throw new AccountingApiError(404, 'missing')
        }
        if (action === 'reverse') {
          const reversalId = nextId++
          const reversal = summary(reversalId, {
            entry_no: `JE-${String(reversalId).padStart(6, '0')}`,
            memo: `Reversal of ${current.entry_no}`,
          })
          details.set(reversalId, { ...reversal, lines: clone(current.lines) })
          journals = [...journals, reversal]
          return {
            entry_id: id,
            entry_no: reversal.entry_no,
            revision: 1,
            posted: false,
            reversal_id: reversalId,
            replayed: false,
          }
        }
        const updated: JournalDetail = {
          ...current,
          posted: true,
          voided: action === 'void' ? true : current.voided,
          revision: current.revision + 1,
        }
        details.set(id, updated)
        journals = journals.map((entry) =>
          entry.id === id ? { ...entry, posted: true, voided: updated.voided, revision: updated.revision } : entry,
        )
        return {
          entry_id: id,
          entry_no: updated.entry_no,
          revision: updated.revision,
          posted: true,
          reversal_id: 0,
          replayed: false,
        }
      },
    ),
    getTrialBalance: vi.fn(async () => ({
      as_of: '2026-02-01',
      accounts: [],
      total_debit_cents: 0,
      total_credit_cents: 0,
    })),
  }

  const references = {
    get: vi.fn(async (_slug: string, kind: string) => ({
      kind,
      items:
        kind === 'tax-codes'
          ? [
              { id: 40, code: 'HST', name: 'HST 13%', rate: '13', applies_to: 'both', is_active: true },
              { id: 41, code: 'SALE', name: 'Sale only', rate: '5', applies_to: 'sale_only', is_active: true },
            ]
          : [],
    })),
  }
  return { api, references: references as unknown as Pick<ReferenceListsApi, 'get'> }
}

async function mountView(api: AccountingApi, references?: ReturnType<typeof makeFake>['references'], createTemplate?: import('@/journalTemplates/api').JournalTemplatesApi['create']) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/:company/accounting/journal-entries/:entry?',
        name: 'accounting-journals',
        component: JournalEntriesView,
      },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/:company/recurring-journal/create', name: 'recurring-journal-create', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/accounting/journal-entries')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(JournalEntriesView, {
    props: { api, references: references ?? { get: async (_slug, kind) => ({ kind, items: [] }) }, loadContacts: async () => [], templates: { list: async () => ({ items: [] }), create: createTemplate } },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

async function openEntry(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], id: number) {
  const entryNo = `JE-${String(id).padStart(6, '0')}`
  const row = wrapper
    .findAll('[data-testid="journal-row"]')
    .find((candidate) => candidate.text().includes(entryNo))
  expect(row).toBeTruthy()
  await row?.get('button').trigger('click')
  await flushPromises()
  expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain(entryNo)
}

async function fillBalancedLines(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper']) {
  const selects = wrapper.findAll('[data-testid="journal-line-account"]')
  const debits = wrapper.findAll('[data-testid="journal-line-debit"]')
  const credits = wrapper.findAll('[data-testid="journal-line-credit"]')
  await chooseCombo(selects[0]!, 1)
  await debits[0].setValue('100.00')
  await chooseCombo(selects[1]!, 2)
  await credits[1].setValue('100.00')
}

describe('JournalEntriesView', () => {
  it('lists entries with status badges and loads the selected detail lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    const rows = wrapper.findAll('[data-testid="journal-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Draft')
    expect(rows[1].text()).toContain('Posted')

    await rows[0].get('button').trigger('click')
    await flushPromises()

    expect(fake.api.getJournal).toHaveBeenCalledWith('acme', 10)
    const detail = wrapper.get('[data-testid="journal-detail"]')
    expect(detail.text()).toContain('JE-000010')
    expect(wrapper.get('[data-testid="journal-lines"]').text()).toContain('1000 — Cash')
    expect(wrapper.get('[data-testid="journal-lines"]').text()).toContain('100.00')
    expect(wrapper.find('[data-testid="edit-journal"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="post-journal"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="void-journal"]').exists()).toBe(false)
  })

  it('pages to the next window and shows voided entries', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    expect(wrapper.findAll('[data-testid="journal-row"]')).toHaveLength(2)
    await wrapper.get('[data-testid="journal-next"]').trigger('click')
    await flushPromises()

    expect(fake.api.listJournals).toHaveBeenLastCalledWith('acme', {
      q: undefined,
      status: undefined,
      page: 2,
      per_page: 25,
    })
    const rows = wrapper.findAll('[data-testid="journal-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Voided')
    expect(wrapper.get('[data-testid="journal-next"]').attributes('disabled')).toBeDefined()
  })

  it('sends a typed new line contact with the journal save', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.listAllAccounts).mockResolvedValueOnce([account(1, '1000', 'Bank', 'asset'), account(2, '4000', 'Revenue', 'income'), {
        ...account(3, '1100', 'Receivables', 'asset'), subtype: 'accounts_receivable',
      }])
    const { wrapper } = await mountView(fake.api, fake.references)

    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    await wrapper.get('#journal-date').setValue('2026-02-10')
    await fillBalancedLines(wrapper)
    await chooseCombo(wrapper.findAll('[data-testid="journal-line-account"]')[0]!, 3)
    await wrapper.get('[data-testid="journal-line-contact"]').setValue('Fresh Customer')
    await wrapper.get('[data-testid="journal-line-new-contact-start"]').trigger('click')
    expect(wrapper.get<HTMLInputElement>('[data-testid="journal-line-new-contact"]').element.value).toBe('Fresh Customer')
    await flushPromises()

    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createJournal).toHaveBeenCalledWith('acme', expect.objectContaining({
      lines: [
        expect.objectContaining({ new_contact_name: 'Fresh Customer' }),
        expect.anything(),
      ],
    }))
  })

  it('captures the selected accounts as a template through the naming dialog', async () => {
    const fake = makeFake()
    const createTemplate = vi.fn(async () => ({ id: 52, record_id: 'template-52', name: 'Month end', is_active: true, line_count: 2, updated: '', lines: [] }))
    const { wrapper } = await mountView(fake.api, fake.references, createTemplate)
    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    await fillBalancedLines(wrapper)
    const opener = wrapper.get('[data-testid="open-journal-save-template"]')
    await opener.trigger('click')
    const dialog = wrapper.get<HTMLDialogElement>('dialog[aria-label="Save as template"]')
    expect(dialog.element.open).toBe(true)
    await dialog.trigger('cancel')
    expect(dialog.element.open).toBe(false)
    expect(createTemplate).not.toHaveBeenCalled()
    await opener.trigger('click')
    await dialog.get('[data-testid="journal-template-name"]').setValue('Month end')
    await dialog.get('form').trigger('submit')
    await flushPromises()
    expect(createTemplate).toHaveBeenCalledWith('acme', {
      name: 'Month end', is_active: true,
      lines: [
        { account_id: 1, debit: '100.00', credit: '', memo: '' },
        { account_id: 2, debit: '', credit: '100.00', memo: '' },
      ],
    })
    expect(dialog.element.open).toBe(false)
  })

  it('uses the detail URL and restores the list from its back link', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake.api, fake.references)
    await openEntry(wrapper, 10)
    expect(router.currentRoute.value.path).toBe('/acme/accounting/journal-entries/10')
    expect(wrapper.find('[data-testid="journal-list"]').exists()).toBe(false)
    await wrapper.get('a[href="/acme/accounting/journal-entries"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="journal-list"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="journal-detail"]').exists()).toBe(false)
  })

  it('uses the journal account default regardless of tax side and preserves chosen tax', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.listAllAccounts).mockResolvedValueOnce([
      { ...account(1, '1000', 'Cash'), default_tax_code_id: 40 },
      { ...account(2, '4000', 'Revenue', 'income'), default_tax_code_id: 41 },
    ])
    const { wrapper } = await mountView(fake.api, fake.references)

    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    const selects = wrapper.findAll('[data-testid="journal-line-account"]')
    await chooseCombo(selects[0]!, 1)
    await flushPromises()
    expect((wrapper.findAll('[data-testid="journal-line-tax"]')[0].element as HTMLSelectElement).value).toBe('40')

    // A tax already chosen stays.
    await chooseCombo(selects[0]!, 2)
    await flushPromises()
    expect((wrapper.findAll('[data-testid="journal-line-tax"]')[0].element as HTMLSelectElement).value).toBe('40')

    // A journal can use a sale-only account default.
    await chooseCombo(selects[1]!, 2)
    await flushPromises()
    expect((wrapper.findAll('[data-testid="journal-line-tax"]')[1].element as HTMLSelectElement).value).toBe('41')
  })

  it('creates a balanced draft with exact integer cents and live totals', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    await wrapper.get('#journal-date').setValue('2026-02-10')
    await wrapper.get('#journal-memo').setValue('Adjustment')
    await fillBalancedLines(wrapper)
    await flushPromises()

    expect(wrapper.get('[data-testid="journal-balance-status"]').text()).toBe('Balanced')
    expect(wrapper.get('[data-testid="journal-totals"]').text()).toContain('100.00')

    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createJournal).toHaveBeenCalledWith('acme', {
      date: '2026-02-10',
      memo: 'Adjustment',
      lines: [
        { account_id: 1, debit_cents: 10000, credit_cents: 0, memo: '' },
        { account_id: 2, debit_cents: 0, credit_cents: 10000, memo: '' },
      ],
    })
    expect(wrapper.text()).toContain('saved as a draft')
    expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain('JE-000100')
  })

  it('blocks an unbalanced draft before sending it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    const selects = wrapper.findAll('[data-testid="journal-line-account"]')
    const debits = wrapper.findAll('[data-testid="journal-line-debit"]')
    const credits = wrapper.findAll('[data-testid="journal-line-credit"]')
    await chooseCombo(selects[0]!, 1)
    await debits[0].setValue('100.00')
    await chooseCombo(selects[1]!, 2)
    await credits[1].setValue('99.00')
    await flushPromises()

    expect(wrapper.get('[data-testid="journal-balance-status"]').text()).toBe('Not balanced')
    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createJournal).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="journal-editor"]').text()).toContain(
      'Debits and credits must balance before saving.',
    )
  })

  it('retries a backdated save after confirming the warning', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)
    vi.mocked(fake.api.createJournal).mockRejectedValueOnce(
      new AccountingApiError(409, 'Confirm the backdated journal warning before continuing.'),
    )

    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    await wrapper.get('#journal-date').setValue('2026-02-10')
    await fillBalancedLines(wrapper)
    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.api.createJournal).toHaveBeenCalledTimes(1)
    const warning = wrapper.get('[data-testid="warning-confirm"]')
    expect(warning.text()).toContain('Confirmation required')

    await wrapper.get('[data-testid="warning-confirm-yes"]').trigger('click')
    await flushPromises()

    expect(fake.api.createJournal).toHaveBeenCalledTimes(2)
    expect(vi.mocked(fake.api.createJournal).mock.calls[1][1]).toEqual(
      expect.objectContaining({ confirm_warnings: true, date: '2026-02-10' }),
    )
    expect(wrapper.find('[data-testid="warning-confirm"]').exists()).toBe(false)
  })

  it('edits a draft with its current revision', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await openEntry(wrapper, 10)
    await wrapper.get('[data-testid="edit-journal"]').trigger('click')
    expect((wrapper.get('#journal-memo').element as HTMLInputElement).value).toBe('Draft entry')
    const picks = wrapper.findAll<HTMLSelectElement>('[data-testid="journal-line-tax"]')
    expect(picks.map((pick) => pick.element.selectedOptions[0]?.text)).toEqual(['No tax', 'No tax'])
    await picks[0]!.setValue('40')
    expect(picks[0]!.element.selectedOptions[0]?.text).toBe('HST · 13%')
    await picks[0]!.setValue('')
    expect(picks[0]!.element.selectedOptions[0]?.text).toBe('No tax')
    await picks[1]!.setValue('41')

    await wrapper.get('#journal-memo').setValue('Updated memo')
    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.api.updateJournal).toHaveBeenCalledWith(
      'acme',
      10,
      expect.objectContaining({
        revision: 1, memo: 'Updated memo', date: '2026-02-01',
        lines: [expect.not.objectContaining({ tax_code_id: expect.anything() }), expect.objectContaining({ tax_code_id: 41 })],
      }),
    )
    expect(wrapper.text()).toContain('Entry JE-000010 updated.')
  })

  it('keeps a saved tax code when it is absent from the active choices', async () => {
    const fake = makeFake()
    const saved = detailFor(summary(10, { memo: 'Inactive tax on an existing line' }))
    saved.lines[0]!.tax_code_id = 94
    vi.mocked(fake.api.getJournal).mockResolvedValueOnce(saved)
    const { wrapper } = await mountView(fake.api, fake.references)

    await openEntry(wrapper, 10)
    await wrapper.get('[data-testid="edit-journal"]').trigger('click')
    const tax = wrapper.findAll<HTMLSelectElement>('[data-testid="journal-line-tax"]')
    expect(tax[0]?.element.selectedOptions[0]?.text).toBe('Saved tax code #94')
    expect(tax[1]?.element.selectedOptions[0]?.text).toBe('No tax')
    await wrapper.get('[data-testid="journal-editor"]').trigger('submit')
    await flushPromises()
    expect(fake.api.updateJournal).toHaveBeenCalledWith('acme', 10, expect.objectContaining({
      lines: [expect.objectContaining({ tax_code_id: 94 }), expect.not.objectContaining({ tax_code_id: expect.anything() })],
    }))
  })

  it('posts a draft and then offers void and reverse', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await openEntry(wrapper, 10)
    await wrapper.get('[data-testid="post-journal"]').trigger('click')
    await flushPromises()

    expect(fake.api.runJournalAction).toHaveBeenCalledWith('acme', 10, 'post', { revision: 1 })
    expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain('Posted')
    expect(wrapper.find('[data-testid="void-journal"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reverse-journal"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="post-journal"]').exists()).toBe(false)
  })

  it('voids a posted entry only after confirmation', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await openEntry(wrapper, 11)
    await wrapper.get('[data-testid="void-journal"]').trigger('click')
    expect(wrapper.find('[data-testid="action-confirm"]').exists()).toBe(true)
    expect(fake.api.runJournalAction).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="action-confirm-yes"]').trigger('click')
    await flushPromises()

    expect(fake.api.runJournalAction).toHaveBeenCalledWith('acme', 11, 'void', { revision: 2 })
    expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain('Voided')
    expect(wrapper.text()).toContain('voided')
  })

  it('reverses a posted entry into a draft with today as the reversal date', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)

    await openEntry(wrapper, 11)
    await wrapper.get('[data-testid="reverse-journal"]').trigger('click')
    await wrapper.get('[data-testid="action-confirm-yes"]').trigger('click')
    await flushPromises()

    expect(fake.api.runJournalAction).toHaveBeenCalledWith('acme', 11, 'reverse', {
      revision: 2,
      date: todayDateString(),
    })
    expect(fake.api.getJournal).toHaveBeenLastCalledWith('acme', 100)
    expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain('JE-000100')
    expect(wrapper.get('[data-testid="journal-detail"]').text()).toContain('Draft')
  })

  it('adds and removes the chosen line and closes the template dialog', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api, fake.references)
    await wrapper.get('[data-testid="new-journal"]').trigger('click')
    const memos = () => wrapper.findAll<HTMLInputElement>('[data-testid="journal-line-debit"]').map((input) => input.element.value)
    const before = memos().length
    await wrapper.get('[data-testid="add-line"]').trigger('click')
    expect(memos()).toHaveLength(before + 1)
    for (const [index, input] of wrapper.findAll('[data-testid="journal-line-debit"]').entries()) await input.setValue(String(index + 1))
    await wrapper.findAll('[data-testid="remove-line"]')[1]!.trigger('click')
    expect(memos()).toHaveLength(before)
    expect(memos()).not.toContain('2')
    await wrapper.get('[data-testid="open-journal-save-template"]').trigger('click')
    const dialog = wrapper.get('dialog[aria-label="Save as template"]')
    const cancel = dialog.findAll('button').find((node) => node.text() === en.journalCancel)
    await cancel!.trigger('click')
    expect(wrapper.find('[data-testid="journal-template-name"]').exists()).toBe(false)
  })
})
