// @vitest-environment happy-dom
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { JournalTemplatesApi } from '@/journalTemplates/api'
import JournalEntryTemplatesView from './JournalEntryTemplatesView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

const template = {
  id: 4,
  record_id: 'rec-4',
  name: 'Monthly rent',
  is_active: true,
  line_count: 2,
  updated: '2026-04-01 00:00:00.000Z',
}

function makeFake() {
  const list = vi.fn(async () => ({ items: [template] }))
  const get = vi.fn(async () => ({
    ...template,
    lines: [
      { account_id: 1, debit_cents: 120000, credit_cents: 0, memo: 'Rent' },
      { account_id: 2, debit_cents: 0, credit_cents: 120000, memo: '' },
    ],
  }))
  const create = vi.fn(async () => template)
  const update = vi.fn(async () => template)
  const remove = vi.fn(async () => undefined)
  const createDraft = vi.fn(async () => ({
    entry_id: 12,
    entry_no: 'JE-0012',
    revision: 1,
    posted: false,
    reversal_id: 0,
    replayed: false,
  }))
  return { list, get, create, update, remove, createDraft } as unknown as JournalTemplatesApi & {
    list: typeof list
    get: typeof get
    create: typeof create
    update: typeof update
    remove: typeof remove
    createDraft: typeof createDraft
  }
}

const leaseProbe = {
  acquire: vi.fn(async () => ({ acquired: true, token: 'lease-token', version: '1', enabled: false })),
  heartbeat: vi.fn(async () => ({ status: 'ok' })),
  release: vi.fn(async () => undefined),
}

async function mountAt(path: string, api: JournalTemplatesApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/journal-entry-templates', name: 'journal-entry-templates', component: JournalEntryTemplatesView },
      {
        path: '/:company/journal-entry-templates/create',
        name: 'journal-entry-templates-create',
        component: JournalEntryTemplatesView,
      },
      {
        path: '/:company/journal-entry-templates/:id/edit',
        name: 'journal-entry-templates-edit',
        component: JournalEntryTemplatesView,
      },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(JournalEntryTemplatesView, {
    props: {
      references: { get: async (_slug, kind) => ({ kind, items: [] }) },
      api,
      locks: leaseProbe,
      accountsApi: {
        listAllAccounts: vi.fn(async () => [
          {
            id: 1,
            parent_id: 0,
            code: '6000',
            name: 'Rent expense',
            type: 'expense',
            subtype: 'expense',
            normal_balance: 'debit',
            description: '',
            active: true,
            system: false,
            balance_cents: 0,
            updated: '2026-04-01',
          },
          {
            id: 2,
            parent_id: 0,
            code: '1000',
            name: 'Cash',
            type: 'asset',
            subtype: 'bank',
            normal_balance: 'debit',
            description: '',
            active: true,
            system: false,
            balance_cents: 0,
            updated: '2026-04-01',
          },
        ]),
      } as never,
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('JournalEntryTemplatesView', () => {
  it('lists templates and creates a draft through the journal service', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/journal-entry-templates', fake)

    expect(fake.list).toHaveBeenCalledWith('acme', 1)
    expect(wrapper.get('[data-testid="journal-templates-table"]').text()).toContain('Monthly rent')
    expect(wrapper.get('[data-testid="journal-templates-table"]').text()).toContain('2')

    await wrapper.get('[data-testid="journal-template-create-draft-4"]').trigger('click')
    await flushPromises()

    expect(fake.createDraft).toHaveBeenCalledWith(
      'acme',
      4,
      expect.objectContaining({ memo: 'Monthly rent' }),
      expect.any(String),
    )
    expect(wrapper.text()).toContain('JE-0012')
  })

  it('saves a new balanced layout', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountAt('/acme/journal-entry-templates/create', fake)

    await wrapper.get('[data-testid="journal-template-name"]').setValue('Monthly rent')
    await chooseCombo(wrapper.get('[data-testid="journal-template-account-0"]'), 1)
    await wrapper.get('[data-testid="journal-template-debit-0"]').setValue('1200.00')
    await chooseCombo(wrapper.get('[data-testid="journal-template-account-1"]'), 2)
    await wrapper.get('[data-testid="journal-template-credit-1"]').setValue('1200.00')
    await wrapper.get('[data-testid="journal-template-form"]').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith('acme', {
      name: 'Monthly rent',
      is_active: true,
      lines: [
        { account_id: 1, debit: '1200.00', credit: '', memo: '' },
        { account_id: 2, debit: '', credit: '1200.00', memo: '' },
      ],
    })
    expect(router.currentRoute.value.name).toBe('journal-entry-templates')
  })

  it('reloads the form when the route changes without a remount', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountAt('/acme/journal-entry-templates', fake)

    await router.push('/acme/journal-entry-templates/4/edit')
    await flushPromises()

    expect(fake.get).toHaveBeenCalledWith('acme', 4)
    expect(leaseProbe.acquire).toHaveBeenCalledWith('acme', 'journal_entry_templates', 'rec-4', false)
    expect((wrapper.get('[data-testid="journal-template-name"]').element as HTMLInputElement).value).toBe(
      'Monthly rent',
    )

    await router.push('/acme/journal-entry-templates/create')
    await flushPromises()

    expect((wrapper.get('[data-testid="journal-template-name"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.findAll('[data-testid^="journal-template-account-"]').length).toBe(2)
  })

  it('does not create a draft from an inactive template', async () => {
    const fake = makeFake()
    vi.mocked(fake.list).mockResolvedValueOnce({ items: [{ ...template, is_active: false }] })
    const { wrapper } = await mountAt('/acme/journal-entry-templates', fake)

    const button = wrapper.get('[data-testid="journal-template-create-draft-4"]')
    expect(button.attributes('disabled')).toBeDefined()
    await button.trigger('click')
    await flushPromises()
    expect(fake.createDraft).not.toHaveBeenCalled()
  })

  it('loads an existing template into the editor', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/journal-entry-templates/4/edit', fake)

    expect(fake.get).toHaveBeenCalledWith('acme', 4)
    expect(leaseProbe.acquire).toHaveBeenCalledWith('acme', 'journal_entry_templates', 'rec-4', false)
    expect((wrapper.get('[data-testid="journal-template-name"]').element as HTMLInputElement).value).toBe(
      'Monthly rent',
    )
    expect(wrapper.get('[data-testid="journal-template-lines"]').text()).toContain('1200.00')
  })

  it('removes the chosen line', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/journal-entry-templates/create', fake)
    const add = wrapper.findAll('button').find((node) => /add line/i.test(node.text()))
    await add!.trigger('click')
    expect(wrapper.findAll('[data-testid^="journal-template-account-"]')).toHaveLength(3)
    await wrapper.get('[data-testid="journal-template-remove-1"]').trigger('click')
    expect(wrapper.findAll('[data-testid^="journal-template-account-"]')).toHaveLength(2)
  })
})
