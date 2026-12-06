// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { en } from '@/i18n/en'
import { consentRequest, decideConsent } from '@/oauth/api'
import OAuthConsentView from './OAuthConsentView.vue'
import AuthorizedAppsView from './AuthorizedAppsView.vue'

afterEach(() => vi.unstubAllGlobals())

async function mountOAuthView(view: typeof OAuthConsentView | typeof AuthorizedAppsView, path: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/oauth/consent', component: OAuthConsentView },
    { path: '/settings/security', component: AuthorizedAppsView },
  ] })
  await router.push(path)
  const wrapper = mount(view, {
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: { AppShell: { template: '<main><slot /></main>' } },
    },
  })
  await flushPromises()
  return wrapper
}

describe('MCP OAuth screens', () => {
  it('shows the server-verified client, tenant, scopes, and callback before approval', async () => {
    const query = 'client_id=test&code_challenge=challenge&state=one%26two'
    const fragment = btoa(query).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')
    const fetch = vi.fn(async () => Response.json({
      client: 'Connector', company: 'Cedar Ridge Books', scopes: ['mcp:write'],
      redirect_uri: 'https://example.test/callback', consent_token: 'opaque-consent',
    }))
    vi.stubGlobal('fetch', fetch)
    const wrapper = await mountOAuthView(OAuthConsentView, '/oauth/consent#' + fragment)
    expect(consentRequest('#' + fragment)).toBe(query)
    expect(wrapper.text()).toContain('Connector')
    expect(wrapper.text()).toContain('Cedar Ridge Books')
    expect(wrapper.text()).toContain('Propose and confirm ledger entries')
    expect(wrapper.text()).toContain('example.test')
    expect(wrapper.text()).not.toContain('opaque-consent')
    expect(wrapper.findAll('button').map((button) => button.text())).toEqual(['Deny', 'Authorize'])
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(fetch).toHaveBeenCalledWith('/api/lineledger/oauth/consent', expect.objectContaining({
      method: 'POST', body: JSON.stringify({ request: query }),
    }))
  })

  it('sends the staged approval and rejects a callback outside the verified redirect', async () => {
    const fetch = vi.fn(async () => Response.json({ redirect: 'https://attacker.example/callback?code=sensitive' }))
    vi.stubGlobal('fetch', fetch)
    await expect(decideConsent('code_challenge=challenge', {
      client: 'Connector', company: 'Cedar Ridge Books', scopes: ['mcp:read'],
      redirect_uri: 'https://example.test/callback', consent_token: 'opaque-consent',
    }, 'allow')).rejects.toThrow('invalid callback')
    expect(fetch).toHaveBeenCalledWith('/api/lineledger/oauth/consent', expect.objectContaining({
      method: 'POST', body: JSON.stringify({ request: 'code_challenge=challenge', decision: 'allow', consent_token: 'opaque-consent' }),
    }))
  })

  it('asks for the password before approving, without keeping it', async () => {
    const fragment = btoa('client_id=test&code_challenge=challenge').replace(/=+$/, '')
    const preview = { client: 'Connector', company: 'Cedar Ridge Books', scopes: ['mcp:read'], redirect_uri: 'https://example.test/callback', consent_token: 'opaque' }
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json(preview))
      .mockResolvedValueOnce(Response.json({ error: 'password_required' }, { status: 403 }))
      .mockResolvedValueOnce(Response.json({}, { status: 422 }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(Response.json({ redirect: 'https://example.test/callback?code=one' }))
    vi.stubGlobal('fetch', fetch)
    const assign = vi.spyOn(window.location, 'assign').mockImplementation(() => undefined)
    const wrapper = await mountOAuthView(OAuthConsentView, '/oauth/consent#' + fragment)
    const authorize = async () => {
      await wrapper.findAll('button').find((button) => button.text() === 'Authorize')!.trigger('click')
      await flushPromises()
    }
    expect(wrapper.find('#consent-password').exists()).toBe(false)
    await authorize()
    expect(assign).not.toHaveBeenCalled()
    await wrapper.get('#consent-password').setValue('wrong')
    await authorize()
    expect(wrapper.text()).toContain('The password is incorrect.')
    expect((wrapper.get('#consent-password').element as HTMLInputElement).value).toBe('')
    expect(assign).not.toHaveBeenCalled()
    await wrapper.get('#consent-password').setValue('right')
    await authorize()
    expect(fetch.mock.calls.map((call) => call[0])).toEqual([
      '/api/lineledger/oauth/consent', '/api/lineledger/oauth/consent',
      '/api/lineledger/auth/confirm-password', '/api/lineledger/auth/confirm-password', '/api/lineledger/oauth/consent',
    ])
    expect(fetch.mock.calls[4]![1].body).not.toContain('right')
    expect(assign).toHaveBeenCalledWith('https://example.test/callback?code=one')
    assign.mockRestore()
  })

  it('requires confirmation before revoking app access and updates the list', async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json({ apps: [{
        client_id: 'app-one', name: 'Connector', companies: ['Cedar Ridge Books'], scopes: ['mcp:read'], sessions: 1,
      }] }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetch)
    const wrapper = await mountOAuthView(AuthorizedAppsView, '/settings/security')
    expect(wrapper.text()).toContain('Read company data')
    expect(wrapper.text()).toContain('Cedar Ridge Books')
    await wrapper.get('button').trigger('click')
    expect(fetch).toHaveBeenCalledTimes(1)
    await wrapper.findAll('button').find((button) => button.text() === 'Confirm revoke')?.trigger('click')
    await flushPromises()
    expect(fetch).toHaveBeenCalledWith('/api/lineledger/oauth/apps/app-one', expect.objectContaining({ method: 'DELETE' }))
    expect(wrapper.text()).toContain('You have no active app connections.')
  })
})
