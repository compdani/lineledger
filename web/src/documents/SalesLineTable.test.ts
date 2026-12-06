// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'
import SalesLineTable from './SalesLineTable.vue'

afterEach(() => vi.restoreAllMocks())

describe('SalesLineTable', () => {
  it('adds and focuses a row only when tabbing forward from the last editable field', async () => {
    vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue({ length: 1 } as DOMRectList)
    const rows = ref([1, 2])
    const wrapper = mount({
      components: { SalesLineTable },
      setup: () => ({ rows }),
      template: `
        <SalesLineTable company="acme" layout="estimate-lines" @add-line="rows.push(rows.length + 1)">
          <thead><tr><th>Item</th><th>Tax</th></tr></thead>
          <tbody v-for="row in rows" :key="row">
            <tr data-line-row>
              <td><input :aria-label="'Item ' + row"></td>
              <td><select :aria-label="'Tax ' + row"><option>None</option></select><input disabled></td>
            </tr>
          </tbody>
        </SalesLineTable>`,
    }, { attachTo: document.body })

    async function tab(label: string, shiftKey = false): Promise<boolean> {
      const element = wrapper.get(`[aria-label="${label}"]`).element as HTMLElement
      element.focus()
      const event = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true, shiftKey })
      element.dispatchEvent(event)
      await flushPromises()
      return event.defaultPrevented
    }

    try {
      expect(await tab('Tax 1')).toBe(false)
      expect(await tab('Item 2')).toBe(false)
      expect(await tab('Tax 2', true)).toBe(false)
      expect(wrapper.findAll('tr[data-line-row]')).toHaveLength(2)
      expect(await tab('Tax 2')).toBe(true)
      expect(wrapper.findAll('tr[data-line-row]')).toHaveLength(3)
      expect(document.activeElement).toBe(wrapper.get('[aria-label="Item 3"]').element)
    } finally {
      wrapper.unmount()
    }
  })
})
