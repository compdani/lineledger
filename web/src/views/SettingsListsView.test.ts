// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearCompanyFeaturesCache } from '@/companies/features'
import { en } from '@/i18n/en'
import {
  ReferenceListsApiError,
  type ReferenceListKind,
  type ReferenceListsApi,
} from '@/reference/api'
import ListCsvImport from '@/reference/ListCsvImport.vue'
import SettingsListsView from './SettingsListsView.vue'

afterEach(() => {
  clearCompanyFeaturesCache()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

function makeFake() {
  const get = vi.fn(async (_slug: string, kind: ReferenceListKind) => {
    switch (kind) {
      case 'payment-terms':
        return {
          kind,
          items: [
            { id: 1, record_id: 'pt-1', name: 'Net 30', days: 30, is_active: true },
            { id: 2, record_id: 'pt-2', name: 'Due on receipt', days: 0, is_active: true },
          ],
        }
      case 'tax-codes':
        return {
          kind,
          items: [
            {
              id: 7,
              record_id: 'tc-7',
              code: 'GST',
              name: 'Goods and services tax',
              rate: '5.00000',
              agency_id: 0,
              applies_to: 'both',
              is_recoverable: true,
              is_active: true,
            },
          ],
        }
      case 'classifications':
        return {
          kind,
          items: [{ id: 31, record_id: 'cls-31', name: 'East Region', is_active: true }],
        }
      case 'locations':
        return {
          kind,
          items: [{ id: 41, record_id: 'loc-41', name: 'Chapel A', is_active: true }],
        }
      case 'funds':
        return {
          kind,
          items: [
            { id: 51, record_id: 'fund-51', name: 'General Fund', fund_type: 'general', is_default: true, is_active: true },
          ],
        }
      case 'items':
        return {
          kind,
          items: [{ id: 9, record_id: 'it-9', sku: 'SKU-9', name: 'Widget', is_active: false }],
        }
      case 'item-categories':
        return {
          kind,
          items: [{ id: 5, record_id: 'ic-5', name: 'Parts', parent_id: 0, parent_name: '', is_active: true }],
        }
      default:
        return { kind, items: [] }
    }
  })
  const create = vi.fn(async () => ({ id: 10 }))
  const update = vi.fn(async () => ({ id: 1 }))
  const remove = vi.fn(async () => undefined)
  return { get, create, update, remove } as unknown as ReferenceListsApi & {
    get: typeof get
    create: typeof create
    update: typeof update
    remove: typeof remove
  }
}

async function mountView(api: ReferenceListsApi, locks?: unknown, path = '/acme/settings/lists?tab=payment-terms', chart = true) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/settings/lists', name: 'settings-lists', component: SettingsListsView }],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(SettingsListsView, {
    props: {
      api,
      locks: locks as never,
      accountsApi: chart ? { listAllAccounts: vi.fn(async () => []) } as never : undefined,
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper }
}

describe('SettingsListsView', () => {
  it('opens a list from the directory without loading other lists', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, undefined, '/acme/settings/lists')
    expect(fake.get).not.toHaveBeenCalled()
    const directory = wrapper.get('[data-testid="all-lists"]')
    const terms = directory.findAll('a').find(link => link.text() === 'Payment terms')
    expect(terms).toBeDefined()
    await terms!.trigger('click')
    await flushPromises()
    expect(fake.get).toHaveBeenCalledExactlyOnceWith('acme', 'payment-terms')
    expect(wrapper.get('[data-testid="list-table"]').text()).toContain('Net 30')
  })

  it('lists payment terms from the read-only staff endpoint', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.get).toHaveBeenCalledWith('acme', 'payment-terms')
    const table = wrapper.get('[data-testid="list-table"]').text()
    expect(table).toContain('Net 30')
    expect(table).toContain('30')
    expect(table).toContain('Due on receipt')
  })

  it('switches to tax codes and shows the exact stored rate', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="list-tab-tax-codes"]').trigger('click')
    await flushPromises()

    expect(fake.get).toHaveBeenCalledWith('acme', 'tax-codes')
    const table = wrapper.get('[data-testid="list-table"]').text()
    expect(table).toContain('GST')
    expect(table).toContain('5.00000%')
    expect(table).toContain('Yes')
  })

  it('lists the reporting-dimension tabs and their fund type', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="list-tab-classifications"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="list-table"]').text()).toContain('East Region')

    await wrapper.get('[data-testid="list-tab-locations"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="list-table"]').text()).toContain('Chapel A')

    await wrapper.get('[data-testid="list-tab-funds"]').trigger('click')
    await flushPromises()
    const table = wrapper.get('[data-testid="list-table"]').text()
    expect(table).toContain('General Fund')
    expect(table).toContain('General fund')
  })

  it('shows an empty state for a list without rows', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="list-tab-tax-agencies"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="list-empty"]').text()).toContain('This list is empty')
  })

  it('creates a payment term through the staff write endpoint', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="list-new"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="list-field-name"]').setValue('Net 15')
    await wrapper.get('[data-testid="list-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith('acme', 'payment-terms', {
      name: 'Net 15',
      days: 30,
      is_active: true,
    })
  })


  it('hides the class, location and asset-category tabs when their switches are off', async () => {
    const fake = makeFake()
    vi.stubGlobal('fetch', vi.fn(async () =>
      new Response(JSON.stringify({
        features: {
          features_classes: false,
          features_locations: false,
          features_fixed_assets: false,
        },
      }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
    ))
    const { wrapper } = await mountView(fake)
    await flushPromises()

    expect(wrapper.find('[data-testid="list-tab-classifications"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="list-tab-locations"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="list-tab-asset-categories"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="list-tab-payment-terms"]').exists()).toBe(true)
  })

  it('acquires a lease before editing and sends it with the save', async () => {
    const fake = makeFake()
    const acquire = vi.fn(async () => ({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v1',
      noun: 'payment term',
    }))
    const locks = {
      acquire,
      heartbeat: vi.fn(async () => ({ status: 'held' })),
      release: vi.fn(async () => undefined),
    }
    const { wrapper } = await mountView(fake, locks)

    await wrapper.get('[data-testid="list-edit-1"]').trigger('click')
    await flushPromises()
    expect(acquire).toHaveBeenCalledWith('acme', 'payment_terms', 'pt-1', false)
    expect(wrapper.get('[data-testid="list-editor"]').text()).toContain('Edit row')

    await wrapper.get('[data-testid="list-field-name"]').setValue('Net 45')
    await wrapper.get('[data-testid="list-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith(
      'acme',
      'payment-terms',
      1,
      { name: 'Net 45', days: 30, is_active: true },
      { token: 't'.repeat(40), version: 'v1' },
    )
  })

  it('opens the tab named by the deep-link query', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, undefined, '/acme/settings/lists?tab=tax-codes')

    expect(fake.get).toHaveBeenCalledWith('acme', 'tax-codes')
    expect(wrapper.get('[data-testid="list-table"]').text()).toContain('GST')
  })

  it('creates a tax code with a five-decimal rate as exact basis points', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, undefined, '/acme/settings/lists?tab=tax-codes')

    await wrapper.get('[data-testid="list-new"]').trigger('click')
    await flushPromises()
    await wrapper.get('#list-code').setValue('QST')
    await wrapper.get('#list-code-name').setValue('Quebec sales tax')
    await wrapper.get('#list-rate').setValue('9.97555')
    await wrapper.get('[data-testid="list-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith('acme', 'tax-codes', {
      code: 'QST',
      name: 'Quebec sales tax',
      rate_basis_points: '997.555',
      agency_id: null,
      applies_to: 'both',
      is_recoverable: true,
      is_active: true,
    })
  })

  it('edits an item category name, parent and active flag under a lease', async () => {
    const fake = makeFake()
    const acquire = vi.fn(async () => ({ acquired: true, token: 't'.repeat(40), version: 'v1' }))
    const { wrapper } = await mountView(
      fake,
      { acquire, heartbeat: vi.fn(async () => ({ status: 'held' })), release: vi.fn(async () => undefined) },
      '/acme/settings/lists?tab=item-categories',
    )

    expect(wrapper.get('[data-testid="list-table"]').text()).toContain('Parts')
    await wrapper.get('[data-testid="list-edit-5"]').trigger('click')
    await flushPromises()
    expect(acquire).toHaveBeenCalledWith('acme', 'item_categories', 'ic-5', false)
    await wrapper.get('[data-testid="list-field-name"]').setValue('Hardware')
    await wrapper.get('[data-testid="list-parent-category"]').setValue('0')
    await wrapper.get('[data-testid="list-field-active"]').setValue(false)
    await wrapper.get('[data-testid="list-editor"]').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith(
      'acme',
      'item-categories',
      5,
      { name: 'Hardware', parent_id: null, is_active: false },
      { token: 't'.repeat(40), version: 'v1' },
    )
  })

  it('deletes an unused item category under the editor lease', async () => {
    const fake = makeFake()
    const acquire = vi.fn(async () => ({ acquired: true, token: 't'.repeat(40), version: 'v1' }))
    const { wrapper } = await mountView(
      fake,
      { acquire, heartbeat: vi.fn(async () => ({ status: 'held' })), release: vi.fn(async () => undefined) },
      '/acme/settings/lists?tab=item-categories',
    )

    await wrapper.get('[data-testid="list-edit-5"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="list-delete"]').trigger('click')
    await flushPromises()

    expect(fake.remove).toHaveBeenCalledWith('acme', 'item-categories', 5, {
      token: 't'.repeat(40),
      version: 'v1',
    })
    expect(wrapper.text()).toContain('Category deleted.')
  })

  it('surfaces the server error message', async () => {
    const fake = makeFake()
    vi.mocked(fake.get).mockRejectedValueOnce(new ReferenceListsApiError(403, 'Not allowed.'))
    const { wrapper } = await mountView(fake)

    expect(wrapper.text()).toContain('Not allowed.')
  })
  it('puts the item editor and both imports in Lists', async () => {
    const fake = makeFake()
    const load = vi.fn(async () => new Response(JSON.stringify({ items: [], next_after: null })))
    vi.stubGlobal('fetch', load)
    const { wrapper } = await mountView(fake, undefined, '/acme/settings/lists?tab=items')
    expect(wrapper.find('[data-testid="new-item"]').exists()).toBe(true)
    await wrapper.get('[data-testid="new-item"]').trigger('click')
    await flushPromises()
    const urls = load.mock.calls.map(([url]: unknown[]) => String(url))
    expect(urls.some((url) => url.endsWith('/settings/lists/items/account-options'))).toBe(true)
    expect(urls.some((url) => /companies\/acme\/accounts/.test(url))).toBe(false)
    expect(fake.get).not.toHaveBeenCalledWith('acme', 'items')
    const itemLoads = () => load.mock.calls.filter(([url]: unknown[]) => /\/items\?/.test(String(url)) || /\/items$/.test(String(url))).length
    const before = itemLoads()
    expect(before).toBeGreaterThan(0)
    wrapper.getComponent(ListCsvImport).vm.$emit('imported', 4)
    await flushPromises()
    expect(itemLoads()).toBeGreaterThan(before)
    expect(wrapper.text()).toContain('4 new items imported.')

    await wrapper.get('[data-testid="list-tab-item-categories"]').trigger('click')
    await flushPromises()
    const categories = () => fake.get.mock.calls.filter(([, kind]) => kind === 'item-categories').length
    const loads = categories()
    wrapper.getComponent(ListCsvImport).vm.$emit('imported', 2)
    await flushPromises()
    expect(categories()).toBe(loads + 1)
    expect(wrapper.text()).toContain('2 new item categories imported.')

    await wrapper.get('[data-testid="list-tab-payment-terms"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ListCsvImport).exists()).toBe(false)
  })

  it('loads asset accounts without the chart of accounts, and offers no delete', async () => {
    const fake = makeFake()
    const base = fake.get.getMockImplementation()!
    fake.get.mockImplementation(async (slug, kind) => kind === 'asset-categories'
      ? { kind, items: [{ id: 6, record_id: 'ac-6', name: 'Vans', is_active: true }] as never } : base(slug, kind))
    const load = vi.fn(async (url: string) => new Response(JSON.stringify({ items: String(url).endsWith('/settings/lists/asset-categories/account-options?editing_id=6')
      ? [{ id: 15, code: '1500', name: 'Vehicles', type: 'asset', subtype: 'fixed_asset', active: true }] : [] })))
    vi.stubGlobal('fetch', load)
    const locks = { acquire: vi.fn(async () => ({ acquired: true, token: 't', version: '1' })), heartbeat: vi.fn(async () => ({ status: 'held' })), release: vi.fn() }
    const { wrapper } = await mountView(fake, locks, '/acme/settings/lists?tab=payment-terms', false)
    await wrapper.get('[data-testid="list-tab-asset-categories"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="list-edit-6"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="list-editor"]').text()).toContain('Vehicles')
    expect(wrapper.find('[data-testid="list-delete"]').exists()).toBe(false)
    expect(load.mock.calls.some(([url]) => /companies\/acme\/accounts/.test(String(url)))).toBe(false)
  })

  it('opens the list editor in a modal dialog and closes it on Cancel or Escape while releasing its lock', async () => {
    const fake = makeFake()
    const locks = {
      acquire: vi.fn(async () => ({ acquired: true, token: 'tok', version: '1' })),
      heartbeat: vi.fn(async () => ({ status: 'held' })),
      release: vi.fn(async () => undefined),
    }
    const { wrapper } = await mountView(fake, locks)
    await wrapper.get('[data-testid="list-edit-1"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="list-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    expect(locks.release).toHaveBeenCalled()

    await wrapper.get('[data-testid="list-new"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('dialog').trigger('cancel')
    await flushPromises()
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
  })
})
