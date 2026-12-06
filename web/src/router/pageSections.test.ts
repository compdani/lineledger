import { expect, it } from 'vitest'
import type { CompanyMembership } from '@/auth/types'
import { companyPageAccess } from './pageSections'

const member = (sections: string[], disabled: string[] = [], role = 'custom') =>
  ({ id: 'c1', slug: 'acme', name: 'Acme', role, sections, disabled_sections: disabled }) as CompanyMembership

it('decides every page by its longest route name and the report it shows', () => {
  for (const [name, sections, report, want] of [
    ['settings-lists', ['lists'], '', 'allowed'],
    ['settings-lists', ['settings'], '', 'forbidden'],
    ['report-viewer', ['payroll'], 'payroll.reports.register', 'allowed'],
    ['report-viewer', ['reports'], 'payroll.reports.register', 'forbidden'],
    ['report-viewer', ['inventory'], 'reports.inventory-movement', 'allowed'],
    ['report-print', ['reports'], 'reports.inventory-movement', 'forbidden'],
    ['report-viewer', ['reports'], 'reports.income-statement', 'allowed'],
    ['staff-home', [], '', 'allowed'],
    ['contacts', ['employees'], '', 'allowed'],
  ] as const) {
    expect(companyPageAccess(name, member([...sections]), report), `${name} ${report} ${sections}`).toBe(want)
  }
})

it('hides a page when a section it needs is off', () => {
  expect(companyPageAccess('contacts', member(['customers'], ['vendors']), '')).toBe('allowed')
  expect(companyPageAccess('recurring-show', member(['customers'], ['vendors']), '')).toBe('disabled')
  expect(companyPageAccess('quickbooks-import', member(['settings', 'accounting'], ['accounting']), '')).toBe('disabled')
})

it('opens opening balances for the owner only', () => {
  expect(companyPageAccess('opening-balances', member(['accounting'], [], 'owner'), '')).toBe('allowed')
  expect(companyPageAccess('opening-balances', member(['accounting'], [], 'admin'), '')).toBe('forbidden')
})
