<script setup lang="ts">
import { identifierLabel } from '@/format'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { attachmentsApi, type AttachmentsApi } from '@/attachments/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  inboxApi,
  InboxApiError,
  type AccountOption,
  type ContactOption,
  type InboxApi,
  type InboxDetail,
  type PromotionPayload,
  type ReviewLine,
  type TaxCodeOption,
} from '@/documents/inboxApi'

const props = defineProps<{ api?: InboxApi; attachments?: AttachmentsApi }>()
const api = props.api ?? inboxApi
const filesApi = props.attachments ?? attachmentsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

interface EditableLine {
  account_id: number | null
  description: string
  amount: string
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  tax_override: string
  secondary_tax_override: string
}

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const itemID = computed(() => Number(route.params.id ?? 0))
const detail = ref<InboxDetail | null>(null)
const lines = ref<EditableLine[]>([])
const documentType = ref('bill')
const vendor = ref('')
const date = ref('')
const contactID = ref<number | null>(null)
const paymentAccountID = ref<number | null>(null)
const bankLineID = ref<number | null>(null)
const loading = ref(true)
const busy = ref(false)
const errorText = ref('')
const fieldError = ref('')
const previewURL = ref('')

const item = computed(() => detail.value?.item)
const options = computed(() => detail.value?.options)
const categoryReason = computed(() => detail.value?.defaults.category_reason ?? '')

const offeredContacts = computed<ContactOption[]>(() => {
  const contacts = options.value?.contacts ?? []
  if (documentType.value === 'bill') return contacts.filter((contact) => contact.is_vendor)
  if (documentType.value === 'reimbursement') return contacts.filter((contact) => contact.is_employee)
  return contacts
})

function accountOffered(account: AccountOption): boolean {
  if (documentType.value === 'reimbursement') return account.type === 'expense'
  if (documentType.value === 'bill') return ['expense', 'asset', 'liability'].includes(account.type)
  return true
}

const offeredAccounts = computed<AccountOption[]>(() => {
  const offered = (options.value?.accounts ?? []).filter(accountOffered)
  const used = new Set(lines.value.map((line) => line.account_id).filter((id): id is number => id !== null))
  const extra = (options.value?.accounts ?? []).filter((account) => used.has(account.id) && !offered.includes(account))
  return [...offered, ...extra]
})

const offeredTaxCodes = computed<TaxCodeOption[]>(() => options.value?.tax_codes ?? [])

function moneyToCents(value: string): number {
  const cleaned = value.replace(/[^0-9.-]/g, '').trim()
  if (cleaned === '' || cleaned === '-' || cleaned === '.') return 0
  const parsed = Number(cleaned)
  if (!Number.isFinite(parsed)) return 0
  return Math.round(parsed * 100)
}

function centsToMoney(cents: number): string {
  return (cents / 100).toFixed(2)
}

function taxRate(codeID: number | null): number {
  if (codeID === null) return 0
  const code = offeredTaxCodes.value.find((candidate) => candidate.id === codeID)
  return code ? code.rate_bp : 0
}

function lineTax(line: EditableLine): number {
  if (line.tax_code_id === null) return 0
  if (line.tax_override.trim() !== '') return moneyToCents(line.tax_override)
  return Math.round((moneyToCents(line.amount) * taxRate(line.tax_code_id)) / 10000)
}

function lineSecondaryTax(line: EditableLine): number {
  if (line.secondary_tax_code_id === null) return 0
  if (line.secondary_tax_override.trim() !== '') return moneyToCents(line.secondary_tax_override)
  return Math.round((moneyToCents(line.amount) * taxRate(line.secondary_tax_code_id)) / 10000)
}

function lineTotal(line: EditableLine): number {
  return moneyToCents(line.amount) + lineTax(line) + lineSecondaryTax(line)
}

const totalCents = computed(() => lines.value.reduce((sum, line) => sum + lineTotal(line), 0))

const taxBreakdown = computed(() => {
  const rows = new Map<number, { label: string; rate: string; cents: number }>()
  for (const line of lines.value) {
    for (const [id, cents] of [
      [line.tax_code_id, lineTax(line)],
      [line.secondary_tax_code_id, lineSecondaryTax(line)],
    ] as Array<[number | null, number]>) {
      if (id === null || cents === 0) continue
      const code = offeredTaxCodes.value.find((candidate) => candidate.id === id)
      const row = rows.get(id) ?? { label: code?.code ?? '', rate: code?.rate ?? '0', cents: 0 }
      row.cents += cents
      rows.set(id, row)
    }
  }
  return [...rows.values()]
})

function toEditable(line: ReviewLine): EditableLine {
  return {
    account_id: line.account_id ?? null,
    description: line.description ?? '',
    amount: centsToMoney(line.amount_cents ?? 0),
    tax_code_id: line.tax_code_id ?? null,
    secondary_tax_code_id: line.secondary_tax_code_id ?? null,
    tax_override: line.tax_override_cents != null ? centsToMoney(line.tax_override_cents) : '',
    secondary_tax_override:
      line.secondary_tax_override_cents != null ? centsToMoney(line.secondary_tax_override_cents) : '',
  }
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    detail.value = await api.get(slug.value, itemID.value)
    documentType.value = detail.value.defaults.document_type || 'bill'
    vendor.value = detail.value.defaults.vendor ?? ''
    date.value = detail.value.defaults.date ?? ''
    contactID.value = detail.value.defaults.contact_id ?? null
    lines.value = (detail.value.defaults.lines ?? []).map(toEditable)
    if (lines.value.length === 0) addLine()
    clearContactNotOffered()
    if (detail.value.item.attachment) {
      try {
        const downloaded = await filesApi.download(slug.value, detail.value.item.attachment.id)
        previewURL.value = URL.createObjectURL(downloaded.blob)
      } catch {
        previewURL.value = ''
      }
    }
  } catch (error) {
    errorText.value = error instanceof InboxApiError ? error.message : t('inboxLoadError')
  } finally {
    loading.value = false
  }
}

function clearContactNotOffered(): void {
  if (contactID.value !== null && !offeredContacts.value.some((contact) => contact.id === contactID.value)) {
    contactID.value = null
  }
}

watch(documentType, () => {
  if (documentType.value !== 'bank') bankLineID.value = null
  clearContactNotOffered()
})

function addLine(): void {
  lines.value.push({
    account_id: offeredAccounts.value[0]?.id ?? null,
    description: vendor.value,
    amount: '0.00',
    tax_code_id: null,
    secondary_tax_code_id: null,
    tax_override: '',
    secondary_tax_override: '',
  })
}

function removeLine(index: number): void {
  if (lines.value.length <= 1) return
  lines.value.splice(index, 1)
}

function buildPayload(): PromotionPayload | null {
  fieldError.value = ''
  if (documentType.value !== 'bank' && date.value.trim() === '') {
    fieldError.value = t('inboxDateRequired')
    return null
  }
  if (['bill', 'reimbursement'].includes(documentType.value) && contactID.value === null) {
    fieldError.value = documentType.value === 'bill' ? t('inboxVendorRequired') : t('inboxEmployeeRequired')
    return null
  }
  if (documentType.value === 'expense' && paymentAccountID.value === null) {
    fieldError.value = t('inboxPaymentAccountRequired')
    return null
  }
  if (documentType.value === 'bank' && bankLineID.value === null) {
    fieldError.value = t('inboxBankLineRequired')
    return null
  }
  if (lines.value.length === 0 || lines.value.some((line) => line.account_id === null)) {
    fieldError.value = t('inboxLineAccountRequired')
    return null
  }
  return {
    document_type: documentType.value,
    vendor: vendor.value,
    date: date.value,
    contact_id: contactID.value,
    payment_account_id: documentType.value === 'expense' ? paymentAccountID.value : null,
    bank_line_id: documentType.value === 'bank' ? bankLineID.value : null,
    lines: lines.value.map((line) => ({
      account_id: line.account_id as number,
      description: line.description,
      amount_cents: moneyToCents(line.amount),
      tax_code_id: line.tax_code_id,
      secondary_tax_code_id: line.secondary_tax_code_id,
      tax_override_cents: line.tax_code_id !== null && line.tax_override.trim() !== '' ? moneyToCents(line.tax_override) : null,
      secondary_tax_override_cents:
        line.secondary_tax_code_id !== null && line.secondary_tax_override.trim() !== ''
          ? moneyToCents(line.secondary_tax_override)
          : null,
    })),
  }
}

async function promote(): Promise<void> {
  const payload = buildPayload()
  if (!payload) return
  busy.value = true
  errorText.value = ''
  try {
    const result = await api.promote(slug.value, itemID.value, payload)
    const target =
      result.document_type === 'bill'
        ? 'purchases-bills-show'
        : result.document_type === 'reimbursement'
          ? 'reimbursements-show'
          : 'expenses-show'
    await router.push({ name: target, params: { company: slug.value, id: result.document_id } })
  } catch (error) {
    if (error instanceof InboxApiError) {
      errorText.value = error.message
    } else {
      errorText.value = t('inboxPromotionError')
    }
  } finally {
    busy.value = false
  }
}

function openPreview(): void {
  if (previewURL.value) window.open(previewURL.value, '_blank', 'noopener')
}

onMounted(load)
</script>

<template>
  <AppShell>
    <section class="w-full">
      <RouterLink :to="{ name: 'inbox', params: { company: slug } }" class="text-sm text-muted-foreground hover:underline">
        ← {{ t('inboxBack') }}
      </RouterLink>
      <h1 class="mt-2 text-2xl leading-tight font-semibold tracking-tight">{{ t('inboxReviewHeading') }}</h1>
      <p class="mb-4 text-sm text-muted-foreground">{{ t('inboxReviewIntro') }}</p>

      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="fieldError" kind="error" :message="fieldError" />
      <div v-if="loading" class="py-8 text-sm text-muted-foreground">{{ t('loading') }}</div>

      <template v-else-if="detail && item">
        <div v-if="item.ocr_error" class="mb-4 rounded-md border border-border px-3 py-2 text-sm">
          {{ t('inboxOcrError') }}
        </div>
        <div v-else-if="!detail.ocr_available && !item.extracted?.vendor" class="mb-4 rounded-md border border-border px-3 py-2 text-sm">
          <p class="font-medium">{{ t('inboxAutoFillOff') }}</p>
          <p class="text-muted-foreground">
            <template v-if="!detail.company_ocr_enabled">
              {{ t('inboxOcrCompanyOff') }}
              <RouterLink to="/settings/inbox-email" class="underline">{{ t('inboxOpenSettings') }}</RouterLink>
            </template>
            <template v-else>{{ t('inboxOcrUnavailable') }}</template>
          </p>
        </div>

        <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <div class="ui-card p-4">
            <h2 class="font-medium">{{ item.original_filename || t('inboxDocument') }}</h2>
            <p class="text-xs text-muted-foreground">{{ item.mime }} · {{ identifierLabel(item.source) }}</p>
            <div v-if="previewURL" class="mt-3">
              <img
                v-if="item.attachment?.is_image"
                :src="previewURL"
                :alt="item.original_filename"
                class="max-h-96 w-full rounded border border-border object-contain"
                data-testid="inbox-preview-image"
              />
              <button v-else type="button" class="ui-button ui-button-outline ui-button-sm" data-testid="inbox-open-document" @click="openPreview">
                {{ t('inboxOpenDocument') }}
              </button>
            </div>
          </div>

          <div class="ui-card space-y-3 p-4">
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('inboxCreateAs') }}</span>
              <select v-model="documentType" class="ui-field px-2 py-1.5" data-testid="inbox-document-type">
                <option value="bill">{{ t('inboxTypeBill') }}</option>
                <option value="expense">{{ t('inboxTypeExpense') }}</option>
                <option value="reimbursement">{{ t('inboxTypeReimbursement') }}</option>
                <option value="bank">{{ t('inboxTypeBank') }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('inboxVendor') }}</span>
              <input v-model="vendor" class="ui-field px-2 py-1.5" data-testid="inbox-vendor" />
            </label>
            <template v-if="documentType !== 'bank'">
              <label class="block text-sm">
                <span class="mb-1 block font-medium">{{ documentType === 'reimbursement' ? t('inboxEmployee') : t('inboxContact') }}</span>
                <select v-model="contactID" class="ui-field px-2 py-1.5" data-testid="inbox-contact">
                  <option :value="null">{{ t('inboxSelectContact') }}</option>
                  <option v-for="contact in offeredContacts" :key="contact.id" :value="contact.id">{{ contact.display_name }}</option>
                </select>
              </label>
              <label class="block text-sm">
                <span class="mb-1 block font-medium">{{ t('inboxDate') }}</span>
                <input v-model="date" type="date" class="ui-field px-2 py-1.5" data-testid="inbox-date" />
              </label>
            </template>
            <label v-if="documentType === 'expense'" class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('inboxPaidFrom') }}</span>
              <select v-model="paymentAccountID" class="ui-field px-2 py-1.5" data-testid="inbox-payment-account">
                <option :value="null">{{ t('inboxSelectAccount') }}</option>
                <option v-for="account in options?.payment_accounts ?? []" :key="account.id" :value="account.id">
                  {{ account.code }} — {{ account.name }}
                </option>
              </select>
            </label>
            <label v-if="documentType === 'bank'" class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('inboxBankTransaction') }}</span>
              <select v-model="bankLineID" class="ui-field px-2 py-1.5" data-testid="inbox-bank-line">
                <option :value="null">{{ t('inboxSelectTransaction') }}</option>
                <option v-for="line in options?.bank_lines ?? []" :key="line.id" :value="line.id">
                  {{ line.txn_date }} · {{ (Math.abs(line.amount_cents) / 100).toFixed(2) }} · {{ line.description }}
                </option>
              </select>
            </label>
            <p v-if="categoryReason" class="text-xs text-muted-foreground">{{ t('inboxCategorySuggestion') }} {{ categoryReason }}</p>
          </div>
        </div>

        <div class="ui-card mt-4 overflow-x-auto min-w-0">
          <table class="ui-table">
            <thead class="bg-muted text-left">
              <tr>
                <th class="px-2 py-2">{{ t('inboxCategoryAccount') }}</th>
                <th class="px-2 py-2">{{ t('documentsDescription') }}</th>
                <th class="px-2 py-2 text-right">{{ t('inboxAmount') }}</th>
                <th class="px-2 py-2">{{ t('inboxTax') }}</th>
                <th class="px-2 py-2 text-right">{{ t('inboxTotal') }}</th>
                <th class="px-2 py-2"></th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="(line, index) in lines" :key="index" data-testid="inbox-line-row">
                <td class="px-2 py-2 wrap-anywhere">
                  <select v-model="line.account_id" class="ui-field px-2 py-1" data-testid="inbox-line-account">
                    <option :value="null">{{ t('inboxSelectAccount') }}</option>
                    <option v-for="account in offeredAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
                  </select>
                </td>
                <td class="px-2 py-2 wrap-anywhere">
                  <input v-model="line.description" class="ui-field px-2 py-1" />
                </td>
                <td class="px-2 py-2 text-right whitespace-nowrap tabular-nums">
                  <input v-model="line.amount" class="w-24 rounded-md border border-border px-2 py-1 text-right" data-testid="inbox-line-amount" />
                </td>
                <td class="px-2 py-2 wrap-anywhere">
                  <select v-model="line.tax_code_id" class="ui-field px-1 py-1" data-testid="inbox-line-tax">
                    <option :value="null">{{ t('inboxNoTax') }}</option>
                    <option v-for="code in offeredTaxCodes" :key="code.id" :value="code.id">{{ code.code }} {{ code.rate }}%</option>
                  </select>
                  <input
                    v-if="line.tax_code_id !== null"
                    v-model="line.tax_override"
                    class="mt-1 w-24 rounded-md border border-border px-1 py-1 text-right text-xs"
                    :placeholder="t('inboxAuto')"
                  />
                  <select v-model="line.secondary_tax_code_id" class="ui-field mt-1 px-1 py-1" data-testid="inbox-line-secondary-tax">
                    <option :value="null">{{ t('inboxNoSecondTax') }}</option>
                    <option v-for="code in offeredTaxCodes" :key="code.id" :value="code.id">{{ code.code }} {{ code.rate }}%</option>
                  </select>
                  <input
                    v-if="line.secondary_tax_code_id !== null"
                    v-model="line.secondary_tax_override"
                    class="mt-1 w-24 rounded-md border border-border px-1 py-1 text-right text-xs"
                    :placeholder="t('inboxAuto')"
                  />
                </td>
                <td class="px-2 py-2 text-right font-mono whitespace-nowrap tabular-nums" data-testid="inbox-line-total">{{ (lineTotal(line) / 100).toFixed(2) }}</td>
                <td class="px-2 py-2 text-right whitespace-nowrap tabular-nums">
                  <button type="button" class="text-xs text-muted-foreground hover:underline" @click="removeLine(index)">{{ t('remove') }}</button>
                </td>
              </tr>
            </tbody>
            <tfoot class="bg-muted">
              <tr v-for="(row, index) in taxBreakdown" :key="index">
                <td colspan="4" class="px-2 py-1 text-right text-sm whitespace-nowrap tabular-nums">{{ row.label }} ({{ row.rate }}%)</td>
                <td class="px-2 py-1 text-right font-mono text-sm whitespace-nowrap tabular-nums">{{ (row.cents / 100).toFixed(2) }}</td>
                <td></td>
              </tr>
              <tr>
                <td colspan="4" class="px-2 py-2 text-right font-semibold whitespace-nowrap tabular-nums">{{ t('inboxTotal') }}</td>
                <td class="px-2 py-2 text-right font-mono font-semibold whitespace-nowrap tabular-nums" data-testid="inbox-total">{{ (totalCents / 100).toFixed(2) }}</td>
                <td></td>
              </tr>
            </tfoot>
          </table>
        </div>

        <div class="mt-4 flex items-center justify-between">
          <button type="button" class="ui-button ui-button-outline ui-button-sm" data-testid="inbox-add-line" @click="addLine">
            {{ t('inboxAddLine') }}
          </button>
          <button
            type="button"
            class="ui-button ui-button-primary ui-button-sm"
            :disabled="busy"
            data-testid="inbox-create-draft"
            @click="promote"
          >
            {{ documentType === 'bank' ? t('inboxRecordTransaction') : t('inboxCreateDraft') }}
          </button>
        </div>
      </template>
    </section>
  </AppShell>
</template>
