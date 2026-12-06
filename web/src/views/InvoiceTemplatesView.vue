<script setup lang="ts">
import SalesLineTable from '@/documents/SalesLineTable.vue'
import SalesLineHeading from '@/documents/SalesLineHeading.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import "@/styles/sales.css"
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiCombo from '@/components/ui/UiCombo.vue'
import UiItemCombo from '@/components/ui/UiItemCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { centsToDecimalString, formatCents, parseDecimalToCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { lineAdjustmentCents, taxCentsFromPercent } from '@/documents/salesTax'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  documentsApi,
  lineSubtotalCents,
  type DocumentsApi,
  type SalesDocumentOptions,
} from '@/documents/api'
import {
  salesTemplatesApi,
  SalesTemplatesApiError,
  type InvoiceTemplateLinePayload,
  type InvoiceTemplatePayload,
  type InvoiceTemplateRow,
  type SalesTemplatesApi,
} from '@/documents/salesTemplatesApi'

const props = defineProps<{ api?: SalesTemplatesApi; documents?: DocumentsApi; locks?: EditLocksApi }>()
const api = props.api ?? salesTemplatesApi
const documents = props.documents ?? documentsApi
const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.company ?? ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const mode = computed<'list' | 'create' | 'edit'>(() => {
  if (route.name === 'invoice-templates-create') return 'create'
  if (route.name === 'invoice-templates-edit') return 'edit'
  return 'list'
})
const lock = useServerEditLock({ locks: props.locks })

interface LineState {
  key: number
  itemId: number | null
  accountId: number | null
  description: string
  quantity: string
  unitPrice: string
  discountPct: string
  markupPct: string
  taxCodeId: number | null
  secondaryTaxCodeId: number | null
  classId: number | null
  locationId: number | null
}

const rows = ref<InvoiceTemplateRow[]>([])
const options = ref<SalesDocumentOptions | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const confirmingDelete = ref<number | null>(null)
const template = ref<InvoiceTemplateRow | null>(null)
const name = ref('')
const isActive = ref(true)
const lines = ref<LineState[]>([])

let nextKey = 0
const field = 'mt-1 ui-field px-3 py-2 text-sm'
const button = 'ui-button ui-button-outline'
const primary = 'ui-button ui-button-primary'

function trimQuantity(raw: string): string {
  const value = raw.trim()
  if (!value.includes('.')) return value
  const trimmed = value.replace(/0+$/, '').replace(/\.$/, '')
  return trimmed || '0'
}

function emptyLine(): LineState {
  return {
    key: ++nextKey,
    itemId: null,
    accountId: null,
    description: '',
    quantity: '1',
    unitPrice: '0.00',
    discountPct: '',
    markupPct: '',
    taxCodeId: null,
    secondaryTaxCodeId: null,
    classId: null,
    locationId: null,
  }
}

function reset(): void {
  name.value = ''
  isActive.value = true
  lines.value = [emptyLine()]
}

function describe(err: unknown): string {
  if (err instanceof SalesTemplatesApiError) {
    return err.status === 0 ? 'The server could not be reached.' : err.message
  }
  return err instanceof Error ? err.message : 'The invoice-template request failed.'
}

async function loadList(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    rows.value = (await api.listInvoiceTemplates(slug.value)).items
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadOptions(): Promise<void> {
  if (options.value) return
  try {
    options.value = await documents.getSalesDocumentOptions(slug.value, 'invoices')
  } catch {
    // Pickers stay empty; text fields still work.
  }
}

function loadTemplate(row: InvoiceTemplateRow): void {
  template.value = row
  name.value = row.name
  isActive.value = row.is_active
  lines.value = row.lines.map((line) => ({
    key: ++nextKey,
    itemId: line.item_id || null,
    accountId: line.account_id || null,
    description: line.description ?? '',
    quantity: trimQuantity(line.quantity),
    unitPrice: centsToDecimalString(line.unit_price_cents),
    discountPct: line.line_discount_pct ?? '',
    markupPct: line.line_markup_pct ?? '',
    taxCodeId: line.tax_code_id || null,
    secondaryTaxCodeId: line.secondary_tax_code_id || null,
    classId: line.class_id || null,
    locationId: line.location_id || null,
  }))
  if (!lines.value.length) lines.value = [emptyLine()]
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  notice.value = ''
  confirmingDelete.value = null
  await lock.release()
  try {
    if (mode.value === 'list') {
      await loadList()
      return
    }
    await loadOptions()
    if (mode.value === 'edit') {
      const id = Number(route.params.id)
      if (!Number.isSafeInteger(id) || id <= 0) {
        error.value = 'Invoice template not found.'
        return
      }
      const row = await api.getInvoiceTemplate(slug.value, id)
      loadTemplate(row)
      await lock.begin(slug.value, 'invoice_templates', row.record_id ?? '')
    } else {
      template.value = null
      reset()
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

function addLine(): void {
  lines.value = [...lines.value, emptyLine()]
}

function removeLine(index: number): void {
  if (lines.value.length <= 1) return
  lines.value = lines.value.filter((_, position) => position !== index)
}

function templateLineAmounts(line: LineState) {
  const unitPrice = parseDecimalToCents(line.unitPrice)
  const gross = unitPrice === null ? null : lineSubtotalCents(unitPrice, line.quantity)
  const adjusted = gross === null ? null : lineAdjustmentCents(gross, line.discountPct, line.markupPct)
  const subtotal = adjusted?.subtotal ?? 0
  const tax = [line.taxCodeId, line.secondaryTaxCodeId].reduce<number>((total, id) => {
    const code = options.value?.tax_codes.find((row) => row.id === id)
    return total + (code ? taxCentsFromPercent(subtotal, code.rate) ?? 0 : 0)
  }, 0)
  return { subtotal, tax, total: subtotal + tax }
}

const templateTotals = computed(() => lines.value.reduce((total, line) => {
  const amount = templateLineAmounts(line)
  return { subtotal: total.subtotal + amount.subtotal, tax: total.tax + amount.tax, total: total.total + amount.total }
}, { subtotal: 0, tax: 0, total: 0 }))

function chooseItem(line: LineState): void {
  const item = options.value?.items.find((row) => row.id === line.itemId)
  if (!item) return
  line.accountId = item.income_account_id || null
  line.description = item.description || item.name
  line.unitPrice = centsToDecimalString(item.default_price_cents)
  line.taxCodeId = item.default_tax_code_id ?? null
  line.secondaryTaxCodeId = item.default_secondary_tax_code_id ?? null
}

function payload(): InvoiceTemplatePayload | null {
  if (!name.value.trim()) {
    error.value = 'Enter a template name.'
    return null
  }
  const bodyLines: InvoiceTemplateLinePayload[] = []
  for (const [index, line] of lines.value.entries()) {
    const cents = parseDecimalToCents(line.unitPrice)
    if (cents === null) {
      error.value = `Enter a valid unit price on line ${index + 1}.`
      return null
    }
    bodyLines.push({
      ...(line.itemId ? { item_id: line.itemId } : {}),
      ...(line.accountId ? { account_id: line.accountId } : {}),
      description: line.description.trim(),
      quantity: line.quantity.trim() || '0',
      unit_price_cents: cents,
      ...(line.discountPct.trim() ? { line_discount_pct: line.discountPct.trim() } : {}),
      ...(line.markupPct.trim() ? { line_markup_pct: line.markupPct.trim() } : {}),
      ...(line.taxCodeId ? { tax_code_id: line.taxCodeId } : {}),
      ...(line.secondaryTaxCodeId ? { secondary_tax_code_id: line.secondaryTaxCodeId } : {}),
      ...(line.classId ? { class_id: line.classId } : {}),
      ...(line.locationId ? { location_id: line.locationId } : {}),
    })
  }
  return { name: name.value.trim(), is_active: isActive.value, lines: bodyLines }
}

async function save(): Promise<void> {
  if (busy.value || lock.blocked.value) return
  error.value = ''
  const body = payload()
  if (!body) return
  busy.value = true
  try {
    if (template.value) {
      await api.updateInvoiceTemplate(slug.value, template.value.id, body, lock.credentials.value)
    } else {
      await api.createInvoiceTemplate(slug.value, body)
    }
    await router.push({ name: 'invoice-templates', params: { company: slug.value } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function confirmDelete(row: InvoiceTemplateRow): Promise<void> {
  if (confirmingDelete.value !== row.id) {
    confirmingDelete.value = row.id
    return
  }
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'invoice_templates', row.record_id ?? '')) {
      error.value = lock.message.value
      return
    }
    await api.deleteInvoiceTemplate(slug.value, row.id, lock.credentials.value)
    notice.value = 'Template deleted.'
    confirmingDelete.value = null
    await loadList()
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

watch(() => route.fullPath, load, { immediate: true })
onMounted(loadOptions)
</script>

<template>
  <AppShell>
    <RouterLink v-if="mode !== 'list'" :to="{ name: 'invoice-templates', params: { company: slug } }" class="text-sm text-primary hover:underline">
          Invoice templates
        </RouterLink>
    <UiPageHeader :title="mode === 'list' ? 'Invoice templates' : template ? 'Edit invoice template' : 'New invoice template'" :description="mode === 'list' ? 'Reusable sets of line items to auto-fill new invoices.' : undefined">
      <RouterLink v-if="mode === 'list'" :to="{ name: 'invoice-templates-create', params: { company: slug } }" :class="primary" data-testid="new-invoice-template">
        <UiIcon name="plus" /> New template
      </RouterLink>
    </UiPageHeader>

    <div class="mt-4 space-y-3">
      <Notice v-if="error" kind="error" :message="error" />
      <Notice v-if="notice" kind="status" :message="notice" />
      <div v-if="lock.blocked.value || lock.state.value === 'lost'" class="rounded-lg border border-amber-300 bg-amber-50 p-4 text-sm text-amber-900">
        <p class="font-medium">This template is being edited elsewhere.</p>
        <p class="mt-1">{{ lock.message.value }}</p>
      </div>
    </div>

    <p v-if="loading" class="mt-5 text-sm text-muted-foreground">Loading invoice templates…</p>

    <section v-else-if="mode === 'list'">
      <div v-if="rows.length" class="mt-5 ui-card overflow-x-auto sales-card-list">
        <table role="table" class="ui-table" data-testid="invoice-template-table">
          <thead role="rowgroup" class="bg-muted"><tr role="row">
            <th role="columnheader" class="p-3">Name</th><th role="columnheader" class="p-3 text-right">Lines</th><th role="columnheader" class="p-3">Status</th><th role="columnheader" class="p-3"></th>
          </tr></thead>
          <tbody role="rowgroup">
            <tr role="row" v-for="row in rows" :key="row.id" class="border-t border-border" :data-testid="`invoice-template-row-${row.id}`">
              <td role="cell" data-card="title" class="p-3 font-medium">
                <RouterLink class="text-primary hover:underline" :to="{ name: 'invoice-templates-edit', params: { company: slug, id: row.id } }">{{ row.name }}</RouterLink>
              </td>
              <td role="cell" data-card="detail" class="p-3 whitespace-nowrap text-right tabular-nums">{{ row.lines.length }}</td>
              <td role="cell" data-card="badge" class="p-3"><UiBadge :tone="row.is_active ? 'positive' : 'neutral'">{{ row.is_active ? 'Active' : 'Inactive' }}</UiBadge></td>
              <td role="cell" data-card="wide" class="p-3 text-right">
                <button type="button" :class="button" :disabled="busy" :data-testid="`delete-invoice-template-${row.id}`" @click="confirmDelete(row)">
                  {{ confirmingDelete === row.id ? 'Confirm delete' : 'Delete' }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="ui-card mt-5 px-4 py-8 text-center text-sm text-muted-foreground">No templates yet.</p>
    </section>

    <form v-else class="mt-5 space-y-4" data-testid="invoice-template-form" @submit.prevent="save">
      <div class="grid gap-4 ui-card bg-card p-4 sm:grid-cols-2">
        <label class="text-sm">Template name
          <input v-model="name" :class="field" required maxlength="255" data-testid="invoice-template-name">
        </label>
        <label class="flex items-end gap-2 pb-2 text-sm">
          <input v-model="isActive" type="checkbox" data-testid="invoice-template-active"> Active
        </label>
      </div>

      <div class="space-y-3">
        <h2 class="flex items-center gap-3 text-sm font-semibold after:h-px after:flex-1 after:bg-border">Line items</h2>
        <SalesLineTable :company="slug" layout="invoice-template-lines" @add-line="addLine">
          <thead role="rowgroup" class="bg-muted">
            <tr role="row">
              <SalesLineHeading column="item">Item</SalesLineHeading>
              <th scope="col" role="columnheader" data-col-flex>Description</th>
              <SalesLineHeading column="account">Account</SalesLineHeading>
              <SalesLineHeading column="qty" numeric>Qty</SalesLineHeading>
              <SalesLineHeading column="unit-price" numeric>Unit price</SalesLineHeading>
              <SalesLineHeading column="discount" numeric>Disc %</SalesLineHeading>
              <SalesLineHeading column="markup" numeric>Markup %</SalesLineHeading>
              <SalesLineHeading column="tax">Tax</SalesLineHeading>
              <SalesLineHeading column="class" v-if="companyFeatures.enabled('features_classes')">Class</SalesLineHeading>
              <SalesLineHeading column="location" v-if="companyFeatures.enabled('features_locations')">Location</SalesLineHeading>
              <SalesLineHeading column="amount" numeric>Amount</SalesLineHeading>
              <th scope="col" role="columnheader" class="sales-col-actions"><span class="sr-only">Line actions</span></th>
            </tr>
          </thead>
          <tbody v-for="(line, index) in lines" :key="line.key" data-testid="invoice-template-line" role="rowgroup">
            <tr role="row" class="sales-line-primary" data-line-row>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Item</span>
                  <UiItemCombo v-model="line.itemId" :class="field" @change="chooseItem(line)"
                    :options="comboOptions(options?.items ?? [], (item) => ({ value: item.id, label: item.name }), { value: null, label: 'No item' })" placeholder="Search items…"
                  />
                </label>
              </td>
              <td role="cell" data-line-description>
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Description</span>
                  <input v-model="line.description" :class="field" data-testid="invoice-template-description">
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Account</span>
                  <UiAccountCombo v-model="line.accountId" :class="field"
                    :options="comboOptions(options?.accounts ?? [], (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }), { value: null, label: 'No account' })" placeholder="Search accounts…"
                  />
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Quantity</span>
                  <input v-model="line.quantity" :class="field" class="text-right tabular-nums" inputmode="decimal" data-testid="invoice-template-quantity">
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Unit price</span>
                  <input v-model="line.unitPrice" :class="field" class="text-right tabular-nums" inputmode="decimal" data-testid="invoice-template-price">
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Disc %</span>
                  <input aria-label="Disc %" v-model="line.discountPct" :class="field" inputmode="decimal">
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Markup %</span>
                  <input aria-label="Markup %" v-model="line.markupPct" :class="field" inputmode="decimal">
                </label>
              </td>
              <td role="cell">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Tax</span>
                  <UiCombo v-model="line.taxCodeId" :class="field"
                    :options="comboOptions(options?.tax_codes ?? [], (code) => ({ value: code.id, label: `${code.code} · ${code.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                  />
                </label>
                <details class="mt-1 text-xs">
                  <summary class="cursor-pointer text-muted-foreground">Tax details</summary>
                  <div class="mt-1 space-y-2">
                    <label class="block min-w-0 text-xs">Second tax
                      <UiCombo v-model="line.secondaryTaxCodeId" :class="field"
                        :options="comboOptions(options?.tax_codes ?? [], (code) => ({ value: code.id, label: `${code.code} · ${code.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                      />
                    </label>
                  </div>
                </details>
              </td>
              <td role="cell" v-if="companyFeatures.enabled('features_classes')">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Class</span>
                  <select aria-label="Class" v-model.number="line.classId" :class="field">
                      <option :value="null">None</option>
                      <option v-for="row in options?.classes ?? []" :key="row.id" :value="row.id">{{ row.name }}</option>
                    </select>
                </label>
              </td>
              <td role="cell" v-if="companyFeatures.enabled('features_locations')">
                <label class="block min-w-0 text-sm">
                  <span class="sales-line-label">Location</span>
                  <select aria-label="Location" v-model.number="line.locationId" :class="field">
                      <option :value="null">None</option>
                      <option v-for="row in options?.locations ?? []" :key="row.id" :value="row.id">{{ row.name }}</option>
                    </select>
                </label>
              </td>
              <td role="cell" class="whitespace-nowrap text-right font-mono">{{ formatCents(templateLineAmounts(line).total) }}</td>
              <td role="cell" class="text-right"><button type="button" class="ui-button ui-button-ghost ui-button-icon ui-button-sm" :disabled="lines.length <= 1" @click="removeLine(index)" tabindex="-1" aria-label="Remove line"><UiIcon name="x-mark" /></button></td>
            </tr>
          </tbody>
        </SalesLineTable>
        <div class="sales-totals flex flex-wrap items-center justify-between gap-3">
          <button type="button" :class="button" data-testid="add-invoice-template-line" @click="addLine">Add line</button>
          <dl class="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <div class="flex gap-1"><dt>Subtotal</dt><dd class="whitespace-nowrap font-mono">{{ formatCents(templateTotals.subtotal) }}</dd></div>
            <div class="flex gap-1"><dt>Tax</dt><dd class="whitespace-nowrap font-mono">{{ formatCents(templateTotals.tax) }}</dd></div>
            <div class="flex gap-1 font-semibold"><dt>Total</dt><dd class="whitespace-nowrap font-mono" data-testid="invoice-template-total">{{ formatCents(templateTotals.total) }}</dd></div>
          </dl>
        </div>
      </div>

      <div class="flex gap-2">
        <button type="submit" :class="primary" :disabled="busy || lock.blocked.value" data-testid="save-invoice-template">Save</button>
        <RouterLink :to="{ name: 'invoice-templates', params: { company: slug } }" :class="button">Cancel</RouterLink>
      </div>
    </form>
  </AppShell>
</template>
