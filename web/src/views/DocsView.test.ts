// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { docBySlug, docPages } from '@/docs/content'
import { en } from '@/i18n/en'
import DocsView from './DocsView.vue'

async function mountAt(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/docs/:slug', name: 'docs', component: DocsView },
      { path: '/companies', name: 'companies', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(DocsView, { global: { plugins: [router, i18n] } })
  await flushPromises()
  return { wrapper }
}

describe('DocsView', () => {
  it('renders a documentation page with its heading and paragraphs', async () => {
    const { wrapper } = await mountAt('/docs/getting-started')

    expect(docPages.length).toBe(35)
    expect(wrapper.get('[data-testid="docs-page"]').text()).toContain('Getting started')
    expect(wrapper.text()).toContain('bookkeeping workspace')
  })

  it('lists every documentation page in the navigation', async () => {
    const { wrapper } = await mountAt('/docs/accounting')
    const links = wrapper.findAll('[data-testid="docs-nav"] a')

    expect(links.length).toBe(35)
    expect(wrapper.get('[data-testid="docs-page"]').text()).toContain('Accounting')
  })

  it('has a titled, non-empty entry for every supported page', () => {
    const slugs = new Set<string>()
    const titles = new Set<string>()
    for (const page of docPages) {
      expect(page.slug).not.toBe('')
      expect(page.title.trim()).not.toBe('')
      expect(page.heading.trim()).not.toBe('')
      expect(page.blocks.length).toBeGreaterThan(0)
      expect(page.paragraphs.length).toBeGreaterThan(0)
      expect(slugs.has(page.slug)).toBe(false)
      expect(titles.has(page.title)).toBe(false)
      slugs.add(page.slug)
      titles.add(page.title)
    }
    expect(slugs.size).toBe(35)
  })

  it('renders ordered lists and callouts from the generated blocks', async () => {
    const { wrapper } = await mountAt('/docs/accounting')

    expect(wrapper.find('ol li').exists()).toBe(true)
    const callouts = wrapper.findAll('[data-testid^="docs-callout-"]')
    expect(callouts.length).toBeGreaterThan(0)
  })

  it('renders a documentation table with its header and cells', async () => {
    const { wrapper } = await mountAt('/docs/accounting')

    const table = wrapper.get('[data-testid="docs-table"]')
    expect(table.text()).toContain('Subtypes')
    expect(table.text()).toContain('Undeposited Funds')
  })

  it('renders documentation figures with their caption and image source', async () => {
    const { wrapper } = await mountAt('/docs/getting-started')

    const figure = wrapper.get('[data-testid="docs-figure"]')
    expect(figure.text()).toContain('organization switcher')
    expect(figure.get('img').attributes('src')).toBe(
      '/docs/screenshots/getting-started/company-switcher.png',
    )
    expect(wrapper.get('[data-testid="docs-page"]').text()).toContain('earlier LineLedger interface')
  })

  it.each([
    ['self-hosting', 'admin:provision', 'php artisan'],
    ['site-administration', 'Public registration starts closed', 'first person to register'],
    ['customer-portal', 'request a code', 'Send sign-in link'],
    ['api', 'Access tokens last 15 minutes', '15-day access token'],
  ])('renders current PocketBase instructions for %s', async (slug, current, obsolete) => {
    const { wrapper } = await mountAt(`/docs/${slug}`)
    const text = wrapper.get('[data-testid="docs-page"]').text()
    expect(text).toContain(current)
    expect(text).not.toContain(obsolete)
  })

  it('credits LineLedger on its own page and uses the Juniper Tally name elsewhere', async () => {
    const credits = docBySlug.get('credits')
    expect(credits?.blocks).toContainEqual({ type: 'heading', text: 'Original idea and system design' })
    expect(credits?.paragraphs.join(' ')).toContain('fork of LineLedger, created by Local Foundry Inc.')
    for (const page of docPages.filter((entry) => entry.slug !== 'credits')) {
      expect(JSON.stringify(page)).not.toMatch(/LineLedger/)
      expect(JSON.stringify(page.blocks.filter((block) => block.type !== 'figure'))).not.toMatch(/\bCheque/)
    }
  })

  it('shows a friendly missing state for an unknown page', async () => {
    const { wrapper } = await mountAt('/docs/not-a-page')

    expect(wrapper.get('[data-testid="docs-missing"]').text()).toContain('Page not found')
  })
})
