import type { CompanyMembership } from '@/auth/types'
import { reportKey } from '@/reports/staff'
import pageSections from './pageSections.json'

const prefixes = Object.keys(pageSections).sort((a, b) => b.length - a.length) as (keyof typeof pageSections)[]

export function companyPageAccess(name: string, company: CompanyMembership, report: string): 'allowed' | 'forbidden' | 'disabled' {
  const prefix = prefixes.find((key) => name.startsWith(key))
  let sections = prefix ? pageSections[prefix] : []
  if (name === 'report-viewer' || name === 'report-print') {
    const key = reportKey(report)
    if (key.startsWith('payroll.reports.')) sections = ['payroll']
    if (key === 'reports.inventory-movement') sections = ['inventory']
  }
  if (!sections.length || !company.sections) return 'allowed'
  const enabled = sections.filter((section) => !company.disabled_sections?.includes(section))
  if (!enabled.length || ((prefix === 'recurring' || name === 'quickbooks-import') && enabled.length !== sections.length)) {
    return 'disabled'
  }
  if (name === 'quickbooks-import' && !sections.every((section) => company.sections?.includes(section))) return 'forbidden'
  if (prefix === 'opening-balances' && company.role !== 'owner') return 'forbidden'
  return enabled.some((section) => company.sections?.includes(section)) ? 'allowed' : 'forbidden'
}
