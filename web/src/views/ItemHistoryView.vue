<script setup lang="ts">
import UiIcon from '@/components/ui/UiIcon.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { formatCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { inventoryApi, type InventoryApi, type ItemResult, type ItemHistoryPage, type ItemHistoryRow } from '@/inventory/api'

const props = defineProps<{ itemsApi?: Pick<InventoryApi, 'getItem' | 'getItemHistory'> }>()
const itemsApi = props.itemsApi ?? inventoryApi
const route = useRoute()
const router = useRouter()
const company = computed(() => String(route.params.company ?? ''))
const itemId = computed(() => Number(route.params.id))
const page = computed(() => {
  const number = Number(route.query.page)
  return Number.isSafeInteger(number) && number > 0 ? number : 1
})
const item = ref<ItemResult>()
const history = ref<ItemHistoryPage>()
const loading = ref(true)
const error = ref('')

function quantity(value: string | undefined): string {
  if (!value) return '0'
  return String(Number(value))
}

const sourceRoutes: Record<string, string> = {
  Bill: 'purchases-bills-show',
  Invoice: 'sales-invoices-show',
  CreditMemo: 'credit-memos-show',
  SalesReceipt: 'sales-receipts-show',
  Reimbursement: 'reimbursements-show',
}

function movementSource(row: ItemHistoryRow) {
  const name = sourceRoutes[row.source]
  if (name && row.source_id) {
    return { name, params: { company: company.value, id: row.source_id } }
  }
  if (row.journal_entry_id) {
    return `/${company.value}/accounting/journal-entries/${row.journal_entry_id}`
  }
}

function movementLabel(source: string): string {
  const labels: Record<string, string> = {
    StockAdjustment: 'Stock adjustment',
    CreditMemo: 'Credit memo',
    SalesReceipt: 'Sales receipt',
    OpeningBalance: 'Opening balance',
  }
  return labels[source] || source || 'Manual'
}

function changePage(page: number): void {
  void router.push({ query: { ...route.query, page: String(page) } })
}

watch([company, itemId, page], async ([slug, id, page], _, onCleanup) => {
  const request = new AbortController()
  onCleanup(() => request.abort())
  if (!slug || !id) return
  loading.value = true
  error.value = ''
  try {
    const [loaded, movements] = await Promise.all([
      itemsApi.getItem(slug, id),
      itemsApi.getItemHistory(slug, id, page, request.signal),
    ])
    if (request.signal.aborted) return
    item.value = loaded
    history.value = movements
  } catch (err) {
    if (!request.signal.aborted) {
      item.value = undefined
      history.value = undefined
      error.value = err instanceof Error ? err.message : 'Could not load item history.'
    }
  } finally {
    if (!request.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>

<template>
  <AppShell>
    <RouterLink :to="`/${company}/inventory`" class="ui-button ui-button-ghost ui-button-sm"><UiIcon name="arrow-left" /> Back to inventory</RouterLink>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading item history…</p>

    <template v-else-if="item">
      <div class="mt-4 flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 class="text-2xl font-semibold">{{ item.name }}</h1>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ item.sku || '—' }}
            <UiBadge v-if="!item.track_inventory" class="ml-2">Not tracked</UiBadge>
          </p>
        </div>
        <div class="text-right">
          <p class="text-xl font-semibold tabular-nums">{{ quantity(item.qty_on_hand) }}</p>
          <p class="text-sm text-muted-foreground">on hand @ {{ formatCents(item.avg_cost_cents) }}/unit</p>
        </div>
      </div>

      <div v-if="history?.items.length" class="mt-6 ui-card overflow-x-auto">
        <table class="ui-table" data-testid="item-history-table">
          <thead class="bg-muted text-left">
            <tr>
              <th scope="col" class="px-3 py-2">Date</th>
              <th scope="col" class="px-3 py-2">Source</th>
              <th scope="col" class="px-3 py-2 text-right">Qty</th>
              <th scope="col" class="px-3 py-2 text-right">Unit cost</th>
              <th scope="col" class="px-3 py-2 text-right">Value</th>
              <th scope="col" class="px-3 py-2">Notes</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="row in history.items" :key="row.id" :class="{ 'opacity-60': row.reversal }">
              <td class="px-3 py-2 whitespace-nowrap">{{ row.movement_date }}</td>
              <td class="px-3 py-2 text-muted-foreground">
                <RouterLink v-if="movementSource(row)" :to="movementSource(row)!" class="underline">
                  {{ movementLabel(row.source) }}<template v-if="row.source_id"> #{{ row.source_id }}</template>
                </RouterLink>
                <template v-else>{{ movementLabel(row.source) }}<template v-if="row.source_id"> #{{ row.source_id }}</template></template>
                <UiBadge v-if="row.reversal" class="ml-2">Reversal</UiBadge>
              </td>
              <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap" :class="Number(row.qty_change) > 0 ? 'text-positive' : 'text-destructive'">{{ quantity(row.qty_change) }}</td>
              <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ formatCents(row.unit_cost_cents) }}</td>
              <td class="px-3 py-2 text-right tabular-nums whitespace-nowrap">{{ formatCents(row.value_cents) }}</td>
              <td class="px-3 py-2 text-muted-foreground">{{ row.notes }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="mt-6 text-sm text-muted-foreground" data-testid="item-history-empty">No movements yet.</p>
      <div v-if="history && history.meta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm">
        <button type="button" :disabled="page <= 1" class="rounded border border-border px-3 py-2 disabled:opacity-50" @click="changePage(page - 1)">Previous</button>
        <span>Page {{ page }} of {{ history.meta.total_pages }}</span>
        <button type="button" :disabled="page >= history.meta.total_pages" class="rounded border border-border px-3 py-2 disabled:opacity-50" @click="changePage(page + 1)">Next</button>
      </div>
    </template>
  </AppShell>
</template>
