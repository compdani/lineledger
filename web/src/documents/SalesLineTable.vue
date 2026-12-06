<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { resizableColumnsDirective } from './resizableColumns.js'

const props = defineProps<{ company: string; layout: string }>()
const emit = defineEmits<{ 'add-line': [] }>()
const table = ref<HTMLTableElement | null>(null)
const fieldSelector = 'input:not([type="hidden"]), select, textarea, summary'
let cleanup: (() => void) | undefined
let headerObserver: MutationObserver | undefined

function connectWidths(): void {
  cleanup?.()
  if (!table.value) return
  const key = `${props.company}:${props.layout}`
  resizableColumnsDirective(table.value, { expression: key }, {
    evaluate: (expression) => expression,
    cleanup: (callback) => { cleanup = callback },
  })
}

onMounted(() => {
  connectWidths()
  const header = table.value?.querySelector('thead tr')
  if (!header) return
  headerObserver = new MutationObserver(connectWidths)
  headerObserver.observe(header, { childList: true })
})
watch(() => [props.company, props.layout], connectWidths, { flush: 'post' })
onBeforeUnmount(() => {
  headerObserver?.disconnect()
  cleanup?.()
})

function lastLine(): HTMLTableRowElement | undefined {
  return Array.from(table.value?.querySelectorAll<HTMLTableRowElement>('tbody tr[data-line-row]') ?? []).at(-1)
}

function fields(container: Element): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(fieldSelector)).filter((field) => {
    if ((field as HTMLInputElement).disabled || field.closest('[hidden]') || !field.getClientRects().length) return false
    const closedDisclosure = field.closest('details:not([open])')
    return field.tagName === 'SUMMARY' || (field.tabIndex >= 0 && !closedDisclosure)
  })
}

async function tabFromLine(event: KeyboardEvent): Promise<void> {
  if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return
  const row = lastLine()
  if (!row?.parentElement || event.target !== fields(row.parentElement).at(-1)) return
  event.preventDefault()
  emit('add-line')
  await nextTick()
  const next = lastLine()
  if (next && next !== row) fields(next)[0]?.focus()
}
</script>

<template>
  <div class="ui-card sales-line-editor relative min-w-0 overflow-x-auto" :class="$attrs.class">
    <table ref="table" :data-testid="$attrs['data-testid']" class="ui-table table-fixed" aria-label="Line items" role="table"
      data-col-flex-min="224" data-col-flex-floor="180" @keydown.tab.capture="tabFromLine">
      <slot />
    </table>
  </div>
</template>

<script lang="ts">
export default { inheritAttrs: false }
</script>

<style scoped>
:deep(.sales-col-actions) {
  width: 3rem;
}
:deep(.sales-line-primary td > label) {
  min-width: 0;
}
:deep(.sales-line-primary td) {
  vertical-align: top;
}
:deep(.sales-line-primary input),
:deep(.sales-line-primary select) {
  min-width: 0;
}
@media (width < 64rem) {
  :deep(.sales-line-primary td[data-line-description]) {
    grid-column: 1 / -1;
  }
  :deep(tfoot) {
    display: table;
    width: 100%;
  }
}
</style>
