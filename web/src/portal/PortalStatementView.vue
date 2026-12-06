<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { formatCents } from '@/accounting/api'
import UiIcon from '@/components/ui/UiIcon.vue'
import { createPortalApi, type PortalApi, type PortalStatement } from './api'
import PortalPDFButton from './PortalPDFButton.vue'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const api = computed(() => props.api ?? createPortalApi('customer'))

const statement = ref<PortalStatement | null>(null)
const start = ref('')
const end = ref('')
const loading = ref(true)
const error = ref('')
let generation = 0

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  try {
    const result = await api.value.getCustomerStatement(props.slug, start.value, end.value)
    if (current === generation) {
      statement.value = result
      start.value = result.start
      end.value = result.end
    }
  } catch {
    if (current === generation) {
      error.value = t('portalStatementError')
    }
  } finally {
    if (current === generation) {
      loading.value = false
    }
  }
}

function pdf(): Promise<Blob> {
  return api.value.customerStatementPDF(props.slug, start.value, end.value)
}

onMounted(load)
watch(() => props.slug, load)
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="portal-statement">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">{{ t('portalStatementHeading') }}</h1>
        <p v-if="statement" class="mt-2 text-sm text-muted-foreground">{{ statement.customer.name }}</p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <RouterLink
          class="ui-button ui-button-outline ui-button-sm"
          :to="{ name: 'customer-home', params: { company: slug } }"
          data-testid="portal-statement-back"
        >
          <UiIcon name="arrow-left" />
          {{ t('portalBackToDashboard') }}
        </RouterLink>
        <PortalPDFButton
          :label="t('portalStatementDownloadPDF')"
          :load="pdf"
          download
          :filename="`statement-${start}-to-${end}.pdf`"
          testid="portal-statement-pdf"
        />
      </div>
    </div>

    <div class="flex flex-wrap items-end gap-3">
      <label class="grid gap-1 text-sm font-medium" for="portal-statement-start">
        <span>{{ t('portalStatementStart') }}</span>
        <input
          id="portal-statement-start"
          v-model="start"
          class="ui-field w-auto"
          type="date"
          data-testid="portal-statement-start"
          @change="load"
        />
      </label>
      <label class="grid gap-1 text-sm font-medium" for="portal-statement-end">
        <span>{{ t('portalStatementEnd') }}</span>
        <input
          id="portal-statement-end"
          v-model="end"
          class="ui-field w-auto"
          type="date"
          data-testid="portal-statement-end"
          @change="load"
        />
      </label>
    </div>

    <p v-if="loading" class="text-sm text-muted-foreground" data-testid="portal-statement-loading">
      {{ t('portalSelfServiceLoading') }}
    </p>
    <p
      v-else-if="error"
      class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm"
      role="alert"
      data-testid="portal-statement-error"
    >
      {{ error }}
    </p>
    <div v-else-if="statement" class="overflow-x-auto rounded-lg border border-border bg-card">
      <table class="ui-table" data-testid="portal-statement-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2 font-medium">{{ t('portalColDate') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('portalColType') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('portalColDocNo') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('portalColDebit') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('portalColCredit') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('portalColBalance') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr class="bg-muted/50">
            <td colspan="5" class="px-3 py-2 italic text-muted-foreground">{{ t('portalStatementOpening') }}</td>
            <td class="px-3 py-2 text-right font-mono tabular-nums" data-testid="portal-statement-opening">
              {{ formatCents(statement.opening_cents) }}
            </td>
          </tr>
          <tr v-if="!statement.lines.length">
            <td colspan="6" class="px-3 py-8 text-center text-muted-foreground" data-testid="portal-statement-empty">
              {{ t('portalStatementEmpty') }}
            </td>
          </tr>
          <tr
            v-for="(line, index) in statement.lines"
            :key="index"
            class="border-t border-border"
            data-testid="portal-statement-row"
          >
            <td class="whitespace-nowrap px-3 py-2">{{ line.date }}</td>
            <td class="px-3 py-2">{{ line.type }}</td>
            <td class="px-3 py-2 font-mono">{{ line.doc_no }}</td>
            <td class="px-3 py-2 text-right font-mono tabular-nums">
              {{ line.debit_cents ? formatCents(line.debit_cents) : '' }}
            </td>
            <td class="px-3 py-2 text-right font-mono tabular-nums">
              {{ line.credit_cents ? formatCents(line.credit_cents) : '' }}
            </td>
            <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(line.running_cents) }}</td>
          </tr>
          <tr class="border-t border-border bg-muted">
            <td colspan="5" class="px-3 py-2 text-right font-semibold">{{ t('portalStatementClosing') }}</td>
            <td class="px-3 py-2 text-right font-mono font-semibold tabular-nums" data-testid="portal-statement-closing">
              {{ formatCents(statement.closing_cents) }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
