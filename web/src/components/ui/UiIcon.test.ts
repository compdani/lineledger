// @vitest-environment happy-dom
import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import navigation from '../../../../internal/web/workspace_navigation.go?raw'
import catalog from '../../../../internal/reporting/catalog.json?raw'
import UiIcon from './UiIcon.vue'

const sources = import.meta.glob('../../**/*.vue', { query: '?raw', import: 'default', eager: true }) as Record<string, string>

it('draws every icon that the menu, the report catalog and the screens name', () => {
  const block = navigation.slice(navigation.indexOf('var navigationIcons'))
  const names = new Set([
    ...[...block.matchAll(/": "([a-z0-9-]+)"/g)].map((match) => match[1]),
    ...[...catalog.matchAll(/"icon": "([a-z0-9-]+)"/g)].map((match) => match[1]),
    ...Object.values(sources).flatMap((source) => [...source.matchAll(/<UiIcon[^>]* name="([a-z0-9-]+)"/g)].map((match) => match[1])),
    ...Object.values(sources).flatMap((source) => [...source.matchAll(/<UiIcon[^>]* :name="[^"]*\? '([a-z0-9-]+)' : '([a-z0-9-]+)'"/g)].flatMap((match) => [match[1], match[2]])),
  ])
  expect(names.size).toBeGreaterThan(50)
  expect([...names].filter((name) => !mount(UiIcon, { props: { name: name! } }).find('svg').exists())).toEqual([])
})
