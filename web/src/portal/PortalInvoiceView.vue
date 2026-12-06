<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { formatCents } from '@/accounting/api'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { createPortalApi, type PortalApi, type PortalInvoiceDetail } from './api'
import PortalPDFButton from './PortalPDFButton.vue'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const route = useRoute()
const api = computed(() => props.api ?? createPortalApi('customer'))

const invoice = ref<PortalInvoiceDetail | null>(null)
const loading = ref(true)
const error = ref('')
let generation = 0

const invoiceID = computed(() => {
  const value = route.params.invoice
  return Array.isArray(value) ? value[0] : value ?? ''
})

function formatQuantity(value: string): string {
  const trimmed = value.includes('.') ? value.replace(/0+$/, '').replace(/\.$/, '') : value
  return trimmed === '' || trimmed === '-' ? '0' : trimmed
}

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  invoice.value = null
  if (!invoiceID.value) {
    error.value = t('portalInvoiceError')
    loading.value = false
    return
  }
  try {
    const result = await api.value.getCustomerInvoice(props.slug, invoiceID.value)
    if (current === generation) {
      invoice.value = result
    }
  } catch {
    if (current === generation) {
      error.value = t('portalInvoiceError')
    }
  } finally {
    if (current === generation) {
      loading.value = false
    }
  }
}

function pdf(): Promise<Blob> {
  return api.value.customerInvoicePDF(props.slug, invoiceID.value)
}

onMounted(load)
watch(() => [props.slug, invoiceID.value], load)
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="portal-invoice">
    <p v-if="loading" class="text-sm text-muted-foreground" data-testid="portal-invoice-loading">
      {{ t('portalSelfServiceLoading') }}
    </p>
    <p
      v-else-if="error"
      class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm"
      role="alert"
      data-testid="portal-invoice-error"
    >
      {{ error }}
    </p>
    <template v-else-if="invoice">
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 class="text-2xl font-semibold" data-testid="portal-invoice-heading">
            {{ t('portalInvoiceHeading', { no: invoice.invoice_no }) }}
          </h1>
          <p class="mt-2 text-sm text-muted-foreground">
            {{ t('portalInvoiceIssued', { date: invoice.invoice_date }) }}
            <template v-if="invoice.due_date"> · {{ t('portalInvoiceDue', { date: invoice.due_date }) }}</template>
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <RouterLink
            class="ui-button ui-button-outline ui-button-sm"
            :to="{ name: 'customer-home', params: { company: slug } }"
            data-testid="portal-invoice-back"
          >
            <UiIcon name="arrow-left" />
            {{ t('portalBackToDashboard') }}
          </RouterLink>
          <PortalPDFButton
            :label="t('portalDownloadInvoicePDF')"
            :load="pdf"
            :filename="`invoice-${invoice.invoice_no}.pdf`"
            testid="portal-invoice-pdf"
          />
          <RouterLink
            v-if="invoice.payments_enabled && invoice.open"
            :to="{ name: 'customer-pay', params: { company: slug } }"
            class="ui-button ui-button-primary ui-button-sm"
            data-testid="portal-invoice-pay"
          >
            <UiIcon name="credit-card" />
            Pay now
          </RouterLink>
        </div>
      </div>

      <div class="overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table" data-testid="portal-invoice-lines">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2 font-medium">{{ t('portalColDescription') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('portalColQuantity') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('portalColUnitPrice') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('portalColAmount') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(line, index) in invoice.lines" :key="index" class="border-t border-border align-top">
              <td class="whitespace-pre-line px-3 py-2">{{ line.description }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatQuantity(line.quantity) }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
          <tfoot class="bg-muted">
            <tr>
              <td colspan="3" class="px-3 py-2 text-right text-muted-foreground">{{ t('portalColSubtotal') }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(invoice.subtotal_cents) }}</td>
            </tr>
            <tr>
              <td colspan="3" class="px-3 py-2 text-right text-muted-foreground">{{ t('portalColTax') }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(invoice.tax_cents) }}</td>
            </tr>
            <tr>
              <td colspan="3" class="px-3 py-2 text-right font-semibold">{{ t('portalColTotal') }}</td>
              <td class="px-3 py-2 text-right font-mono font-semibold tabular-nums">
                {{ formatCents(invoice.total_cents) }} {{ invoice.currency_code }}
              </td>
            </tr>
            <tr>
              <td colspan="3" class="px-3 py-2 text-right font-semibold">{{ t('portalColBalanceDue') }}</td>
              <td class="px-3 py-2 text-right font-mono font-semibold tabular-nums" data-testid="portal-invoice-balance">
                {{ formatCents(invoice.balance_cents) }} {{ invoice.currency_code }}
              </td>
            </tr>
          </tfoot>
        </table>
      </div>

      <div
        v-if="invoice.show_payment_schedule && invoice.payment_schedule?.length"
        class="overflow-x-auto rounded-lg border border-border bg-card"
        data-testid="portal-payment-schedule"
      >
        <h2 class="border-b border-border bg-muted px-4 py-2 text-sm font-semibold">{{ t('portalPaymentSchedule') }}</h2>
        <table class="ui-table">
          <tbody>
            <tr v-for="row in invoice.payment_schedule" :key="row.id" class="border-t border-border">
              <td class="px-4 py-2">{{ row.label }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ row.due_date ?? '' }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(row.amount_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right">
                <UiBadge :tone="row.status === 'paid' ? 'positive' : row.status === 'cancelled' ? 'danger' : 'neutral'">
                  {{ t(`portalPaymentStatus_${row.status}`) }}
                </UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div
        v-if="invoice.balance_cents > 0 && invoice.payment_instructions"
        class="rounded-lg border border-border bg-card p-4"
        data-testid="portal-invoice-payment-instructions"
      >
        <h2 class="text-sm font-semibold">{{ t('portalHowToPay') }}</h2>
        <p class="mt-2 whitespace-pre-line text-sm text-muted-foreground">{{ invoice.payment_instructions }}</p>
      </div>
    </template>
  </section>
</template>
