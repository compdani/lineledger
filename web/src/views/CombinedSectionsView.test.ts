// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { CombinedSection, ReportGroup, ReportGroupsApi } from '@/reports/groups'
import CombinedSectionsView from './CombinedSectionsView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

const group: ReportGroup = {
  id: 'g1',
  name: 'Board pack',
  currency_code: 'USD',
  companies: ['c1', 'c2'],
  can_edit: true,
  settings: {
    lines: [
      { name: 'Sales', type: 'income', accounts: [] },
      { name: 'Services', type: 'income', accounts: [] },
      { name: 'Office equipment', type: 'asset', subtype: 'fixed_asset', accounts: [] },
    ],
    sections: {},
  },
  updated: '2026-01-01 00:00:00.000Z',
}

function makeFake(initial: CombinedSection[] = []) {
  const get = vi.fn(async () => group)
  const sections = vi.fn(async () => ({ items: initial, can_edit: true }))
  const saveSections = vi.fn(async (_id: string, _key: string, next: CombinedSection[]) => ({ items: next, can_edit: true }))
  const update = vi.fn(async (_id: string, payload: unknown) => ({ ...group, ...(payload as object) }))
  const api = {
    get,
    sections,
    saveSections,
    update,
    list: vi.fn(),
    create: vi.fn(),
    remove: vi.fn(),
    report: vi.fn(),
    export: vi.fn(),
  } as unknown as ReportGroupsApi
  return { api, get, sections, saveSections, update }
}

async function mountView(fake: ReturnType<typeof makeFake>, statement: 'income-statement' | 'cash-flow' = 'income-statement') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/report-groups/:group/:statement', name: 'combined-report', component: { template: '<div />' } },
      { path: '/:company/report-groups/:group/:statement/sections', name: 'combined-sections', component: CombinedSectionsView },
    ],
  })
  await router.push(`/acme/report-groups/g1/${statement}/sections`)
  await router.isReady()
  const wrapper = mount(CombinedSectionsView, {
    props: { statement, api: fake.api },
    global: { plugins: [router], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('CombinedSectionsView', () => {
  it('groups combined lines by anchor and saves the mapping', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(wrapper.get('[data-testid="combined-anchor-income"]').text()).toContain('Sales')
    expect(wrapper.get('[data-testid="combined-unassigned-line-1"]').text()).toContain('Services')

    await wrapper.get('[data-testid="combined-new-section-income"]').setValue('Revenue')
    await wrapper.get('[data-testid="combined-section-form-income"]').trigger('submit')
    await wrapper.get('[data-testid="combined-assign-1"]').setValue('Revenue')
    await wrapper.get('[data-testid="combined-sections-save"]').trigger('click')
    await flushPromises()
    expect(fake.saveSections).toHaveBeenCalledWith('g1', 'income-statement', [
      { name: 'Revenue', bucket: 'income', lines: [1] },
    ])
    expect(wrapper.text()).toContain('Section mapping saved.')
  })

  it('renames and reorders sections without moving their assigned lines', async () => {
    const fake = makeFake([
      { name: 'Revenue', bucket: 'income', lines: [0] },
      { name: 'Other', bucket: 'income', lines: [1] },
    ])
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="combined-section-name-Other"]').setValue('Consulting')
    await wrapper.get('[data-testid="combined-move-up-Consulting"]').trigger('click')
    await wrapper.get('[data-testid="combined-sections-save"]').trigger('click')
    await flushPromises()
    expect(fake.saveSections).toHaveBeenCalledWith('g1', 'income-statement', [
      { name: 'Consulting', bucket: 'income', lines: [1] },
      { name: 'Revenue', bucket: 'income', lines: [0] },
    ])
  })

  it('removes a section and leaves its lines unassigned', async () => {
    const fake = makeFake([{ name: 'Revenue', bucket: 'income', lines: [0] }])
    const { wrapper } = await mountView(fake)

    expect(wrapper.get('[data-testid="combined-assigned-0"]').text()).toContain('Sales')
    await wrapper.get('[data-testid="combined-remove-section-Revenue"]').trigger('click')
    expect(wrapper.get('[data-testid="combined-unassigned-line-0"]').text()).toContain('Sales')
  })

  it('changes a cash-flow line activity and clears its old section', async () => {
    const fake = makeFake([{ name: 'Investing', bucket: 'investing', lines: [2] }])
    const { wrapper } = await mountView(fake, 'cash-flow')

    expect(wrapper.get('[data-testid="combined-anchor-investing"]').text()).toContain('Office equipment')
    await wrapper.get('[data-testid="combined-activity-2"]').setValue('operating')
    await flushPromises()
    expect(fake.update).toHaveBeenCalledWith('g1', expect.objectContaining({
      name: 'Board pack',
      companies: ['c1', 'c2'],
      settings: expect.objectContaining({
        lines: expect.arrayContaining([
          expect.objectContaining({ name: 'Office equipment', cash_flow_activity: 'operating' }),
        ]),
      }),
    }))
    expect(fake.sections).toHaveBeenLastCalledWith('g1', 'cash-flow')
  })
})
