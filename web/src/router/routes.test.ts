import { afterEach, describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createAudienceClients, resetClients, useClients } from '@/auth/clients'
import { clearRememberedMe } from '@/auth/session'
import { MemoryStorage } from '@/auth/session-store'
import { createAppRouter } from '@/router'
import { routes } from '@/router/routes'
import { authRecord, installFetch, tokenWithExp } from '@/auth/testing'

const paths = routes.map((route) => route.path)

afterEach(() => {
  resetClients()
  clearRememberedMe()
})

describe('canonical routes', () => {
  it('keeps staff continuation and portal entry paths on the history API', () => {
    for (const path of [
      '/login',
      '/forgot-password',
      '/auth/confirm-verification',
      '/auth/confirm-password-reset',
      '/auth/confirm-email-change',
      '/companies',
      '/welcome',
      '/register',
      '/invitations/:token/accept',
      '/companies/new',
      '/:company/dashboard',
      '/:company/settings/company',
      '/:company/settings/currencies',
      '/:company/settings/lists',
      '/:company/settings/lists/form-styles',
      '/:company/contacts',
      '/:company/import-from-quickbooks',
      '/:company/banking',
      '/:company/banking/register',
      '/:company/transfers',
      '/:company/banking/reconcile',
      '/:company/banking/reconciliations/:id',
      '/:company/banking/imports',
      '/:company/banking/imports/:id',
      '/:company/banking/import',
      '/:company/inventory',
      '/:company/accounting/accounts',
      '/:company/accounting/journal-entries',
      '/:company/recurring-journal',
      '/:company/recurring-journal/create',
      '/:company/recurring-journal/:id',
      '/:company/recurring-journal/:id/edit',
      '/:company/recurring',
      '/:company/recurring/create',
      '/:company/recurring/:id',
      '/:company/recurring/:id/edit',
      '/:company/accounting/assets',
      '/:company/payroll',
      '/:company/payroll/employees',
      '/:company/payroll/employees/:contact/setup',
      '/:company/payroll-schedules',
      '/:company/time-entries',
      '/:company/time-off-policies',
      '/:company/time-off-requests',
      '/:company/payroll/staff-calendar',
      '/:company/pay-runs',
      '/:company/pay-runs/create',
      '/:company/pay-runs/:id',
      '/:company/pay-runs/:id/edit',
      '/:company/tax',
      '/:company/sales/invoices',
      '/:company/invoice-templates',
      '/:company/invoice-templates/create',
      '/:company/invoice-templates/:id/edit',
      '/:company/sales/credit-memos',
      '/:company/sales-receipts',
      '/:company/sales-receipts/create',
      '/:company/sales-receipts/:id',
      '/:company/sales-receipts/:id/edit',
      '/:company/estimates',
      '/:company/estimates/create',
      '/:company/estimates/:id',
      '/:company/estimates/:id/edit',
      '/:company/purchases/bills',
      '/:company/expenses',
      '/:company/expenses/create',
      '/:company/expenses/:id',
      '/:company/expenses/:id/edit',
      '/:company/reports/aging',
      '/:company/reminders',
      '/:company/reports/financial-statements',
      '/:company/reports/trial-balance',
      '/:company/reports/memorized',
      '/settings/inbox-email',
      '/:company/documents',
      '/:company/documents/attached',
      '/:company/documents/folders/:id',
      '/:company/inbox',
      '/:company/inbox/:id',
      '/settings/report-groups',
      '/settings/report-groups/:group/edit',
      '/pay/:company',
      '/pay/:company/login',
      '/pay/:company/invoices/:invoice',
      '/pay/:company/statement',
      '/my-pay/:company',
      '/my-pay/:company/login',
      '/my-pay/:company/info',
      '/my-pay/:company/time',
      '/my-pay/:company/time-off',
      '/settings/profile',
      '/docs/:slug',
      '/support',
      '/support/:id',
      '/admin',
      '/admin/security',
      '/admin/settings',
      '/admin/mail',
      '/admin/users',
      '/admin/support',
      '/admin/support/:id',
      '/admin/companies',
      '/admin/companies/:id',
    ]) {
      expect(paths).toContain(path)
    }
    expect(paths.some((path) => path.includes('#'))).toBe(false)

    const router = createAppRouter(createMemoryHistory())
    expect(router.resolve('/auth/confirm-verification').fullPath).toBe('/auth/confirm-verification')
    expect(router.resolve('/pay/acme').fullPath).toBe('/pay/acme')
    expect(router.resolve('/pay/acme/invoices/41').name).toBe('customer-invoice')
    expect(router.resolve('/pay/acme/statement').name).toBe('customer-statement')
    expect(router.resolve('/my-pay/acme/login').fullPath).toBe('/my-pay/acme/login')
    expect(router.resolve('/my-pay/acme/info').name).toBe('employee-info')
    expect(router.resolve('/my-pay/acme/time').name).toBe('employee-time')
    expect(router.resolve('/my-pay/acme/time-off').name).toBe('employee-time-off')
  })

  it('keeps the legacy settings and docs entry redirects', () => {
    const byPath = new Map(routes.map((route) => [route.path, route]))
    expect(byPath.get('/settings')?.redirect).toBe('/settings/profile')
    expect(byPath.get('/docs')?.redirect).toBe('/docs/getting-started')
  })

  it('redirects the Laravel company settings URL to the company settings screen', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings/companies/acme')
    expect(router.currentRoute.value.name).toBe('settings-company')
    expect(router.currentRoute.value.path).toBe('/acme/settings/company')
  })

  it('redirects the Laravel invoice, credit memo and bill URLs to their screens', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    for (const [legacy, target] of [
      ['/acme/invoices?status=posted', '/acme/sales/invoices?status=posted'],
      ['/acme/credit-memos', '/acme/sales/credit-memos'],
      ['/acme/bills', '/acme/purchases/bills'],
    ]) {
      await router.push(legacy)
      expect(router.currentRoute.value.fullPath).toBe(target)
    }
  })

  it('routes payroll list, create, show and Laravel edit URLs distinctly', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/acme/pay-runs')
    expect(router.currentRoute.value.name).toBe('pay-runs')
    await router.push('/acme/pay-runs/create')
    expect(router.currentRoute.value.name).toBe('pay-runs-create')
    await router.push('/acme/pay-runs/12')
    expect(router.currentRoute.value.name).toBe('pay-runs-show')
    expect(router.currentRoute.value.params.id).toBe('12')
    await router.push('/acme/pay-runs/12/edit')
    expect(router.currentRoute.value.name).toBe('pay-runs-edit')
    expect(router.currentRoute.value.params.id).toBe('12')
    await router.push('/acme/payroll/employees/22/setup')
    expect(router.currentRoute.value.name).toBe('payroll-employee-setup')
  })

  it('keeps the per-list settings URLs working through the combined screen', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    for (const list of [
      'payment-terms',
      'payment-methods',
      'tax-codes',
      'item-categories',
      'asset-categories',
      'items',
    ]) {
      await router.push(`/acme/settings/lists/${list}`)
      expect(router.currentRoute.value.name).toBe('settings-lists')
      expect(router.currentRoute.value.query.tab).toBe(list)
    }
  })

  it('sends an anonymous staff page to login and a validated session to the company list', async () => {
    const storage = new MemoryStorage()
    const clients = createAudienceClients('http://127.0.0.1:8090', storage)
    useClients(clients)
    const anonymous = createAppRouter(createMemoryHistory())
    await anonymous.push('/companies')
    expect(anonymous.currentRoute.value.name).toBe('staff-login')

    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch((call) => {
      expect(call.url.endsWith('/api/lineledger/me')).toBe(true)
      expect(call.url.includes('/auth-refresh')).toBe(false)
      return {
        status: 200,
        json: {
          id: 'user-1',
          email: 'ada@example.test',
          name: 'Ada',
          locale: 'en',
          audience: 'staff',
          companies: [
            { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
            { id: 'c2', slug: 'beta-co', name: 'Beta', role: 'accountant' },
          ],
        },
      }
    })
    try {
      const signedIn = createAppRouter(createMemoryHistory())
      await signedIn.push('/companies')
      expect(signedIn.currentRoute.value.name).toBe('companies')
      await signedIn.push('/acme/settings/currencies')
      expect(signedIn.currentRoute.value.name).toBe('settings-currencies')
      await signedIn.push('/missing/settings/currencies')
      expect(signedIn.currentRoute.value.name).toBe('companies')
      expect(signedIn.currentRoute.value.query.unavailable).toBe('1')
      await signedIn.push('/missing/dashboard')
      expect(signedIn.currentRoute.value.name).toBe('companies')
      expect(signedIn.currentRoute.value.query.unavailable).toBe('1')
      await signedIn.push('/pay/acme')
      expect(signedIn.currentRoute.value.name).toBe('customer-home')
    } finally {
      fetchMock.restore()
    }
  })

  it('uses current /me memberships when navigating to a company', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    let allowed = true
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: allowed ? [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }] : [],
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      await router.push('/companies')
      allowed = false
      await router.push('/acme/dashboard')
      // A staff user with no remaining company lands on company creation, like
      // Laravel's EnsureUserHasCompany middleware.
      expect(router.currentRoute.value.name).toBe('welcome')
    } finally {
      fetchMock.restore()
    }
  })

  it('opens legal review before the workspace and resumes after acceptance', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    let pending = true
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
        ...(pending ? { outstandingLegal: [{ key: 'terms', version: '2026-07-28', url: 'https://lineledger.ca/terms' }] } : {}),
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      await router.push('/acme/dashboard')
      expect(router.currentRoute.value.name).toBe('legal-accept')
      expect(router.currentRoute.value.query.from).toBe('/acme/dashboard')
      pending = false
      await router.replace('/acme/dashboard')
      expect(router.currentRoute.value.name).toBe('staff-home')
    } finally {
      fetchMock.restore()
    }
  })

  it('guards the QuickBooks import route with current company membership', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      await router.push('/acme/import-from-quickbooks')
      expect(router.currentRoute.value.name).toBe('quickbooks-import')
      await router.push('/missing/import-from-quickbooks')
      expect(router.currentRoute.value.name).toBe('companies')
      expect(router.currentRoute.value.query.unavailable).toBe('1')
    } finally {
      fetchMock.restore()
    }
  })

  it('blocks forbidden section pages before mounting and treats disabled sections as missing', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const sections = ['customers']
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'custom' }],
        company_access: { acme: { sections, disabled_sections: ['payroll'] } },
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      await router.push('/acme/sales/invoices/7/edit')
      expect(router.currentRoute.value.name).toBe('sales-invoices-edit')
      for (const path of ['/acme/banking/register', '/acme/reports/reports.income-statement', '/acme/documents/attached', '/acme/import-from-quickbooks']) {
        await router.push(path)
        expect(router.currentRoute.value.name, path).toBe('no-access')
      }
      sections.push('settings')
      await router.push('/acme/import-from-quickbooks')
      expect(router.currentRoute.value.name).toBe('no-access')
      sections.push('accounting', 'payroll')
      await router.push('/acme/import-from-quickbooks')
      expect(router.currentRoute.value.name).toBe('quickbooks-import')
      await router.push('/acme/pay-runs/7')
      expect(router.currentRoute.value.name).toBe('not-found')
      expect(router.currentRoute.value.path).toBe('/acme/pay-runs/7')
      await router.push('/acme/dashboard')
      expect(router.currentRoute.value.name).toBe('staff-home')
    } finally {
      fetchMock.restore()
    }
  })

  it('guards the contacts directory with current company membership', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      await router.push('/acme/contacts')
      expect(router.currentRoute.value.name).toBe('contacts')
      await router.push('/missing/contacts')
      expect(router.currentRoute.value.name).toBe('companies')
      expect(router.currentRoute.value.query.unavailable).toBe('1')
    } finally {
      fetchMock.restore()
    }
  })

  it('guards every accounting workspace route with current company membership', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
      },
    }))
    try {
      const router = createAppRouter(createMemoryHistory())
      const allowed: Array<[string, string]> = [
        ['/acme/banking', 'banking'],
        ['/acme/banking/register', 'banking-register'],
        ['/acme/transfers', 'banking-transfers'],
        ['/acme/banking/reconcile', 'banking-reconcile'],
        ['/acme/banking/reconciliations/123', 'banking-reconciliation-show'],
        ['/acme/banking/rules', 'banking-rules'],
        ['/acme/banking/imports', 'banking-statement-imports'],
        ['/acme/banking/imports/44', 'banking-statement-import'],
        ['/acme/banking/import', 'banking-statement-imports'],
        ['/acme/banking/import?account=2', 'banking-statement-imports'],
        ['/acme/inventory', 'inventory'],
        ['/acme/accounting/accounts', 'accounting-accounts'],
        ['/acme/accounting/journal-entries', 'accounting-journals'],
        ['/acme/accounting/assets', 'accounting-assets'],
        ['/acme/payroll', 'payroll'],
        ['/acme/tax', 'tax-returns'],
        ['/acme/sales/invoices', 'sales-invoices'],
        ['/acme/sales/credit-memos', 'credit-memos'],
        ['/acme/sales-receipts', 'sales-receipts'],
        ['/acme/sales-receipts/create', 'sales-receipts-create'],
        ['/acme/sales-receipts/21', 'sales-receipts-show'],
        ['/acme/sales-receipts/21/edit', 'sales-receipts-edit'],
        ['/acme/purchases/bills', 'purchases-bills'],
        ['/acme/expenses', 'expenses'],
        ['/acme/expenses/create', 'expenses-create'],
        ['/acme/expenses/15', 'expenses-show'],
        ['/acme/expenses/15/edit', 'expenses-edit'],
        ['/acme/donations', 'donations'],
        ['/acme/donations/create', 'donations-create'],
        ['/acme/donations/7', 'donations-show'],
        ['/acme/donations/7/edit', 'donations-edit'],
        ['/acme/grants', 'grants'],
        ['/acme/grants/create', 'grants-create'],
        ['/acme/grants/7', 'grants-show'],
        ['/acme/grants/7/edit', 'grants-edit'],
        ['/acme/members', 'members'],
        ['/acme/members/create', 'members-create'],
        ['/acme/members/7', 'members-show'],
        ['/acme/members/7/edit', 'members-edit'],
        ['/acme/settings/lists/membership-levels', 'settings-membership-levels'],
        ['/acme/reports/donations-by-donor', 'report-viewer'],
        ['/acme/reports/grants-summary', 'report-viewer'],
        ['/acme/reports/membership-roster', 'report-viewer'],
        ['/acme/reports/aging', 'reports-aging'],
        ['/acme/reports/financial-statements', 'reports-statements'],
        ['/acme/reports/trial-balance', 'reports-trial-balance'],
      ]
      for (const [path, name] of allowed) {
        await router.push(path)
        expect(router.currentRoute.value.name).toBe(name)
        if (path.includes('account=2')) {
          expect(router.currentRoute.value.fullPath).toBe('/acme/banking/imports?account=2')
        }
      }
      for (const [path] of allowed) {
        await router.push(path.replace('/acme/', '/missing/'))
        expect(router.currentRoute.value.name).toBe('companies')
        expect(router.currentRoute.value.query.unavailable).toBe('1')
      }
    } finally {
      fetchMock.restore()
    }
  })
})

  it('sends every staff route to legal review until the current documents are accepted', async () => {
    const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
    useClients(clients)
    clients.staff.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch(() => ({
      status: 200,
      json: {
        id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
        companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
        outstandingLegal: [{ key: 'terms', version: '2026-07-28', url: 'https://lineledger.ca/terms' }],
      },
    }))
    try {
      const guarded = routes
        .filter((route) => route.meta?.audience === 'staff' && route.name !== 'legal-accept' && !route.redirect)
        .map((route) => route.path.replace(/:company/g, 'acme').replace(/:[A-Za-z]+/g, '1'))
      expect(guarded.length).toBeGreaterThan(30)
      for (const path of guarded) {
        const router = createAppRouter(createMemoryHistory())
        const canonical = router.resolve(path).fullPath
        await router.push(path)
        expect(router.currentRoute.value.name, path).toBe('legal-accept')
        expect(router.currentRoute.value.query.from, path).toBe(canonical)
      }
    } finally {
      fetchMock.restore()
    }
  })
