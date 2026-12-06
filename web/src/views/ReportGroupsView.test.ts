// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { CompanyMembership } from '@/auth/types'
import type { ReportGroup, ReportGroupsApi } from '@/reports/groups'
import ReportGroupsView from './ReportGroupsView.vue'

afterEach(() => vi.clearAllMocks())

const companies: CompanyMembership[] = [
  { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
  { id: 'c2', slug: 'beta', name: 'Beta', role: 'owner' },
  { id: 'c3', slug: 'gamma', name: 'Gamma', role: 'owner' },
]

const group: ReportGroup = {
  id: 'g1',
  name: 'Board pack',
  currency_code: 'USD',
  companies: ['c1', 'c2'],
  settings: { lines: [{ name: 'Cash', type: 'asset', accounts: [{ company: 'c1', account: 1 }] }] },
  updated: '2026-01-01 00:00:00.000Z',
}

function makeFake() {
  const list = vi.fn(async () => ({ items: [group] }))
  const get = vi.fn(async () => group)
  const create = vi.fn(async () => group)
  const update = vi.fn(async () => group)
  const remove = vi.fn(async () => undefined)
  const api = { list, get, create, update, remove } as unknown as ReportGroupsApi
  return { api, list, get, create, update, remove }
}

async function mountAt(path: string, api: ReportGroupsApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/settings/report-groups', name: 'report-groups-index', component: ReportGroupsView },
      { path: '/settings/report-groups/:group/edit', name: 'report-groups-edit', component: ReportGroupsView },
    ],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(ReportGroupsView, {
    props: { api, companies },
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsNav: true } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('ReportGroupsView', () => {
  it('lists combined report groups', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/settings/report-groups', fake.api)

    expect(fake.list).toHaveBeenCalled()
    const text = wrapper.get('[data-testid="report-groups-table"]').text()
    expect(text).toContain('Board pack')
    expect(text).toContain('USD')
    expect(text).toContain('Acme, Beta')
  })

  it('creates a group from the selected companies', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountAt('/settings/report-groups', fake.api)

    await wrapper.get('[data-testid="report-group-new"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="report-group-name"]').setValue('Leadership')
    await wrapper.get('[data-testid="report-group-company-c1"]').setValue(true)
    await wrapper.get('[data-testid="report-group-company-c2"]').setValue(true)
    await wrapper.get('[data-testid="report-group-form"]').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith({
      name: 'Leadership',
      companies: ['c1', 'c2'],
      settings: {},
    })
    expect(router.currentRoute.value.name).toBe('report-groups-edit')
  })

  it('discards unsaved form input when closed by Cancel or Escape', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/settings/report-groups', fake.api)
    const trigger = wrapper.get('[data-testid="report-group-new"]')
    await trigger.trigger('click')
    await wrapper.get('[data-testid="report-group-name"]').setValue('Discard this')
    await wrapper.get('[data-testid="report-group-cancel"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    await trigger.trigger('click')
    expect(wrapper.get<HTMLInputElement>('[data-testid="report-group-name"]').element.value).toBe('')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    expect(fake.create).not.toHaveBeenCalled()
  })

  it('edits group membership and saves the revision', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/settings/report-groups/g1/edit', fake.api)

    expect(fake.get).toHaveBeenCalledWith('g1')
    await wrapper.get('[data-testid="report-group-name"]').setValue('Board and finance')
    await wrapper.get('[data-testid="report-group-company-c2"]').setValue(false)
    await wrapper.get('[data-testid="report-group-company-c3"]').setValue(true)
    await wrapper.get('[data-testid="report-group-form"]').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith('g1', {
      name: 'Board and finance',
      companies: ['c1', 'c3'],
      settings: {},
      updated: '2026-01-01 00:00:00.000Z',
    })
  })

  it('deletes a group from the list', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/settings/report-groups', fake.api)

    await wrapper.get('[data-testid="report-group-delete-g1"]').trigger('click')
    await flushPromises()

    expect(fake.remove).toHaveBeenCalledWith('g1')
    expect(wrapper.text()).toContain('Report group deleted.')
  })

  it('adds, edits, moves accounts between, and removes combined lines', async () => {
    const fake = makeFake()
    fake.get.mockResolvedValue({
      ...group,
      account_labels: { c1: { '1': '1000 — Checking' }, c2: { '2': '1010 — Operating' } },
      settings: {
        lines: [
          { name: 'Cash', type: 'asset', subtype: 'bank', accounts: [{ company: 'c1', account: 1 }] },
          { name: 'Bank 2', type: 'asset', subtype: 'bank', accounts: [{ company: 'c2', account: 2 }] },
        ],
      },
    })
    const { wrapper } = await mountAt('/settings/report-groups/g1/edit', fake.api)

    expect(wrapper.text()).toContain('1000 — Checking')
    await wrapper.get('[data-testid="new-line-button"]').trigger('click')
    await wrapper.get('[data-testid="line-name-input"]').setValue('Receivables')
    await wrapper.get('[data-testid="line-type-select"]').setValue('asset')
    await wrapper.get('[data-testid="line-form"]').trigger('submit')
    await flushPromises()
    expect(fake.update).toHaveBeenLastCalledWith('g1', expect.objectContaining({
      settings: expect.objectContaining({
        lines: expect.arrayContaining([expect.objectContaining({ name: 'Receivables', type: 'asset' })]),
      }),
    }))

    await wrapper.get('[data-testid="move-account-0-0"]').setValue('1')
    await flushPromises()
    expect(fake.update).toHaveBeenLastCalledWith('g1', expect.objectContaining({
      settings: expect.objectContaining({
        lines: [expect.objectContaining({ name: 'Bank 2', accounts: [{ company: 'c2', account: 2 }, { company: 'c1', account: 1 }] })],
      }),
    }))

    await wrapper.get('[data-testid="reseed-button"]').trigger('click')
    await flushPromises()
    expect(fake.update).toHaveBeenLastCalledWith('g1', expect.objectContaining({ settings: {} }))
  })
})
