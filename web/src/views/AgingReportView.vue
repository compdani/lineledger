<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents, todayDateString } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  DocumentsApiError,
  documentsApi,
  type AgingKind,
  type AgingReport,
  type DocumentsApi,
} from '@/documents/api'

const props = defineProps<{ api?: DocumentsApi }>()

const api = props.api ?? documentsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const asOf = ref(todayDateString())
const kind = ref<AgingKind>('receivable')
const report = ref<AgingReport | null>(null)
const loading = ref(true)
const loadError = ref('')

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
    if (err.status === 0) {
      return t('agingNetworkError')
    }
    return err.message || t('agingUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('agingUnexpectedError')
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    report.value = await api.getAgingReport(slug.value, asOf.value, kind.value)
  } catch (err) {
    loadError.value = describe(err)
    report.value = null
  } finally {
    loading.value = false
  }
}

function setKind(next: AgingKind): void {
  if (kind.value === next) {
    return
  }
  kind.value = next
  void load()
}

watch(
  () => route.params.company,
  () => {
    void load()
  },
)

onMounted(load)
</script>

<template>
  <AppShell>
    <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
    <h1 class="mt-1 text-2xl font-semibold">{{ t('agingTitle') }}</h1>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('agingIntro') }}</p>

    <form class="mt-6 flex flex-wrap items-end gap-3" @submit.prevent="load">
      <label class="grid gap-1 text-sm font-medium" for="aging-as-of">
        <span>{{ t('agingAsOf') }}</span>
        <input
          id="aging-as-of"
          v-model="asOf"
          data-testid="aging-date"
          class="ui-field w-auto"
          type="date"
          required
          @change="load"
        />
      </label>
      <div>
        <span class="block text-sm font-medium">{{ t('agingKind') }}</span>
        <div class="mt-1 inline-flex rounded-lg border border-border bg-muted p-0.5" role="group">
          <button
            type="button"
            data-testid="aging-receivable"
            class="rounded-md px-3 py-1.5 text-sm font-medium transition"
            :class="kind === 'receivable' ? 'bg-card text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'"
            @click="setKind('receivable')"
          >
            {{ t('agingReceivable') }}
          </button>
          <button
            type="button"
            data-testid="aging-payable"
            class="rounded-md px-3 py-1.5 text-sm font-medium transition"
            :class="kind === 'payable' ? 'bg-card text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'"
            @click="setKind('payable')"
          >
            {{ t('agingPayable') }}
          </button>
        </div>
      </div>
      <button
        type="submit"
        data-testid="aging-refresh"
        class="ui-button ui-button-outline"
        :disabled="loading"
      >
        {{ t('agingRefresh') }}
      </button>
    </form>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('agingLoading') }}</p>

    <div v-else-if="report" class="mt-6">
      <p class="text-sm text-muted-foreground">
        {{ t('agingAsOfDate', { date: report.as_of }) }}
      </p>

      <p
        v-if="!report.rows.length"
        class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      >
        {{ t('agingEmpty') }}
      </p>

      <div v-else class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table w-full text-left text-sm" data-testid="aging-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 font-medium">{{ t('agingColContact') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingColCurrent') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingCol1to30') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingCol31to60') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingCol61to90') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingCol90plus') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('agingColTotal') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr
              v-for="row in report.rows"
              :key="row.contact_id"
              :data-testid="`aging-row-${row.contact_id}`"
            >
              <td class="px-4 py-2 font-medium">{{ row.name }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.current_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.b1_30_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.b31_60_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.b61_90_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.b90_plus_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono font-medium tabular-nums">{{ formatCents(row.total_cents) }}</td>
            </tr>
          </tbody>
          <tfoot class="border-t-2 border-border bg-muted" data-testid="aging-totals">
            <tr>
              <th class="px-4 py-2 text-left font-semibold">{{ t('agingTotals') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.current) }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.b1_30) }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.b31_60) }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.b61_90) }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.b90_plus) }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(report.totals.total) }}</th>
            </tr>
          </tfoot>
        </table>
      </div>
    </div>
  </AppShell>
</template>
