// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { en } from '@/i18n/en'
import type { VerificationApi, VerificationManifest } from '@/verification/api'
import VerificationView from './VerificationView.vue'

function manifest(): VerificationManifest {
  return {
    key: 'test-1',
    title: '3-Year Closing Trial Balance',
    company: { id: 'proof-company', name: 'Proof Test Co.' },
    passed: true,
    audit: { passed: true, rows: 226, detail: 'Hash chain intact across 226 immutable audit rows' },
    checkpoints: [
      {
        label: 'Fiscal year ending 2023-12-31',
        as_of: '2023-12-31',
        checks: [
          { name: 'Trial balance is balanced (debits = credits)', passed: true, detail: 'Debits 104,815.00 = Credits 104,815.00' },
        ],
        totals: {},
      },
    ],
    generated_at: '2026-05-30T12:00:00+00:00',
    zip: 'test-1.zip',
    source_files: [{ name: 'source/chart-of-accounts.csv', sha256: 'abc123', bytes: 100 }],
    reports: [],
  }
}

function makeFake(rows: VerificationManifest[] = [manifest()]): VerificationApi {
  return { manifests: vi.fn(async () => rows) }
}

async function mountView(api: VerificationApi) {
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(VerificationView, { props: { api }, global: { plugins: [i18n] } })
  await flushPromises()
  await flushPromises()
  return wrapper
}

describe('VerificationView', () => {
  it('shows passing verification results without authentication', async () => {
    const api = makeFake()
    const wrapper = await mountView(api)

    expect(api.manifests).toHaveBeenCalled()
    const text = wrapper.get('[data-testid="verification-manifest"]').text()
    expect(text).toContain('3-Year Closing Trial Balance')
    expect(text).toContain('Passed')
    expect(text).toContain('Trial balance is balanced (debits = credits)')
    expect(text).toContain('Hash chain intact across 226 immutable audit rows')
    expect(text).toContain('source/chart-of-accounts.csv')
    expect(wrapper.get('[data-testid="verification-download"]').attributes('href')).toBe('/verification/download/test-1')
  })

  it('renders the empty state when nothing has been generated', async () => {
    const wrapper = await mountView(makeFake([]))
    expect(wrapper.text()).toContain('Verification artifacts have not been generated yet')
    expect(wrapper.find('[data-testid="verification-manifest"]').exists()).toBe(false)
  })
})
