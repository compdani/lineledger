import { createRouter, createWebHistory, type Router, type RouterHistory } from 'vue-router'
import { isCompanySlug, type Audience } from '@/auth/constants'
import { companyBySlug } from '@/auth/me'
import { validateSession } from '@/auth/session'
import type { AuthFailure } from '@/auth/types'
import { safeInternalPath } from '@/format'
import { i18n } from '@/i18n'
import { routes } from './routes'
import { companyPageAccess } from './pageSections'

export function createAppRouter(history: RouterHistory = createWebHistory()): Router {
  const router = createRouter({
    history,
    routes,
  })

  router.beforeEach(async (to) => {
    if (to.meta.audience !== 'staff') {
      return true
    }

    try {
      const me = await validateSession('staff')
      if (to.name === 'legal-accept') {
        return me.outstandingLegal?.length ? true : { name: 'companies' }
      }
      if (me.outstandingLegal?.length) {
        return { name: 'legal-accept', query: { from: to.fullPath } }
      }
      if (to.name === 'welcome') {
        // Laravel redirects /welcome to the picker once the user belongs to a
        // company.
        return me.companies.length > 0 ? { name: 'companies' } : true
      }
      if (to.name === 'companies-restore') return true
      if (me.companies.length === 0) {
        // EnsureUserHasCompany: a staff user with no company lands on company
        // creation. The welcome and legal pages stay reachable.
        return { name: 'welcome' }
      }
      if (typeof to.name === 'string' && to.matched.some((record) => record.path.startsWith('/:company/'))) {
        const slug = typeof to.params.company === 'string' ? to.params.company : ''
        if (!isCompanySlug(slug)) {
          return { name: 'not-found' }
        }
        const company = companyBySlug(me, slug)
        if (!company) {
          return { name: 'companies', query: { unavailable: '1' } }
        }
        const report = to.params.report ?? to.params.reportKey
        const decision = companyPageAccess(to.name, company, typeof report === 'string' ? report : '')
        if (decision === 'disabled') {
          return { name: 'not-found', params: { pathMatch: to.path.slice(1).split('/') }, query: to.query }
        }
        if (decision === 'forbidden') return { name: 'no-access' }
      }
      return true
    } catch (err) {
      const failure = asFailure(err)
      if (failure.code === 'network' || failure.code === 'unexpected') {
        const from = safeInternalPath(to.fullPath)
        return { name: 'session-error', query: from ? { from } : { audience: 'staff' satisfies Audience } }
      }
      if (failure.code === 'forbidden') {
        return { name: 'staff-login', query: { notice: 'unavailable' } }
      }
      return to.name === 'oauth-consent' ? { name: 'staff-login', hash: to.hash } : { name: 'staff-login' }
    }
  })

  router.afterEach((to) => {
    if (typeof document === 'undefined') {
      return
    }
    const key = typeof to.meta.title === 'string' ? to.meta.title : 'appName'
    document.title = `${String(i18n.global.t(key))} · Juniper Tally`
  })

  return router
}

function asFailure(err: unknown): AuthFailure {
  if (err && typeof err === 'object' && 'code' in err && 'status' in err) {
    return err as AuthFailure
  }
  return { code: 'unexpected', status: 0, message: '' }
}
