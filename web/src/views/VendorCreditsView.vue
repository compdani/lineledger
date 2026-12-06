<script setup lang="ts">
import { tabToAddLine } from '@/documents/lineEditor'
import PurchaseTotals from '@/documents/PurchaseTotals.vue'
import { useLiveSearch } from '@/documents/liveSearch'
import UiDocumentListCard from '@/components/ui/UiDocumentListCard.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiTaxCombo from '@/components/ui/UiTaxCombo.vue'
import UiItemCombo from '@/components/ui/UiItemCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import { usableDefaultTaxPair } from '@/documents/taxDefaults'
import { formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import NewContactField from '@/components/NewContactField.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useRecordActionLease } from '@/editlock/useRecordActionLease'
import { contactsApi, listAllContacts, type ContactsApi } from '@/contacts/api'
import {
  documentsApi,
  type DocumentsApi,
  type VendorCreditLineInput,
  type VendorCreditResult,
} from '@/documents/api'
import {
  blankPurchaseLine,
  buildPurchaseLine,
  purchaseLineAmounts,
  purchaseLineFromResult,
  prunePurchaseOverrides,
  purchaseDefaultTaxCodeId,
  type PurchaseLineForm,
} from '@/documents/purchaseDocumentForm'
import { type ReferenceListKind, type ReferenceListsApi } from '@/reference/api'

const props = defineProps<{
  locks?: EditLocksApi
  api?: DocumentsApi
  contacts?: Pick<ContactsApi, 'listContacts'>
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  references?: Pick<ReferenceListsApi, 'get'>
}>()

const api = props.api ?? documentsApi
const directory = props.contacts ?? contactsApi
const references = props.references ?? formReferenceOptions('vendor-credits', () => route.params.id)
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const mode = computed(() => {
  switch (route.name) {
    case 'vendor-credits-create':
      return 'create'
    case 'vendor-credits-edit':
      return 'edit'
    case 'vendor-credits-show':
      return 'show'
    default:
      return 'list'
  }
})

type LineDraft = PurchaseLineForm

interface NamedRow {
  id: number
  name: string
  code?: string
  rate?: string
  is_active?: boolean
  description?: string
  income_account_id?: number
  expense_account_id?: number
  default_price_cents?: number
  default_tax_code_id?: number
  default_secondary_tax_code_id?: number
  applies_to?: string
}

let nextLineKey = 0

function blankLine(): LineDraft {
  nextLineKey += 1
  return blankPurchaseLine(nextLineKey)
}

const credits = ref<VendorCreditResult[]>([])
const vendors = ref<FormContactOption[]>([])
const accounts = ref<FormAccountOption[]>([])
const taxCodes = ref<NamedRow[]>([])
const items = ref<NamedRow[]>([])
const classes = ref<NamedRow[]>([])
const locations = ref<NamedRow[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

function vendorCreditQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

async function loadCreditList(): Promise<void> {
  const response = await api.listVendorCredits(slug.value, {
    q: search.value.trim() || undefined,
    status: statusFilter.value || undefined,
    page: listPage.value,
    per_page: 25,
  })
  credits.value = response.items
  listMeta.value = response.meta ?? null
}

const searchOnInput = useLiveSearch(() => {
  if (mode.value === 'list') applyCreditFilters()
})

function applyCreditFilters(): void {
  void changeCreditPage(1)
}

async function changeCreditPage(page: number): Promise<void> {
  listPage.value = Math.max(1, page)
  await router.replace({ query: vendorCreditQuery() })
  busy.value = true
  errorText.value = ''
  try {
    await loadCreditList()
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : t('documentsLoadFailed')
  } finally {
    busy.value = false
  }
}

const { withLease } = useRecordActionLease({
  locks: props.locks,
  onBlocked: (message) => {
    errorText.value = message
  },
})

const formVendor = ref<number | null>(null)
const formNewVendor = ref('')
const formNumber = ref('')
const formDate = ref(todayDateString())
const formMemo = ref('')
const formVendorMessage = ref('')
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')

const current = ref<VendorCreditResult | null>(null)

const selectableAccounts = computed(() =>
  [...accounts.value]
    .sort(
      (a, b) =>
        a.code.localeCompare(b.code, undefined, { numeric: true }) ||
        a.name.localeCompare(b.name) ||
        a.id - b.id,
    ),
)

// Archived vendors keep their names on existing documents but are not offered.
const vendorChoices = computed(() => vendors.value.filter((vendor) => vendor.active !== false || vendor.id === formVendor.value))

const contactName = computed(() => {
  const names = new Map(vendors.value.map((vendor) => [vendor.id, vendor.display_name]))
  return (id: number) => names.get(id) ?? `#${id}`
})

const formTotals = computed(() => {
  let subtotal = 0
  let tax = 0
  for (const line of formLines.value) {
    const amount = purchaseLineAmounts(line, taxCodes.value)
    subtotal += amount.subtotal
    tax += amount.primaryTax + amount.secondaryTax
  }
  return { subtotal, tax, total: subtotal + tax }
})

function statusLabel(status: string): string {
  if (status === 'draft') return t('vendorCreditsStatusDraft')
  if (status === 'posted') return t('vendorCreditsStatusPosted')
  if (status === 'void') return t('vendorCreditsStatusVoid')
  return '—'
}

async function loadReference<T>(kind: ReferenceListKind, target: { value: NamedRow[] }): Promise<void> {
  const response = await references.get<T>(slug.value, kind)
  target.value = (response.items as unknown as NamedRow[]).filter(
    (row) => !props.references || row.is_active !== false,
  )
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const [creditList, vendorList, accountList] = await Promise.all([
      api.listVendorCredits(slug.value, { q: search.value.trim() || undefined, status: statusFilter.value || undefined, page: listPage.value, per_page: 25 }),
      (props.contacts ? listAllContacts(directory, slug.value, { role: 'vendor' }) : formContactOptions(slug.value, 'vendor-credits', route.params.id)),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'vendor-credits', route.params.id)),
    ])
    credits.value = creditList.items
    listMeta.value = creditList.meta ?? null
    vendors.value = vendorList
    accounts.value = accountList
    await Promise.all([
      loadReference<NamedRow>('tax-codes', taxCodes),
      loadReference<NamedRow>('items', items),
      loadReference<NamedRow>('classifications', classes),
      loadReference<NamedRow>('locations', locations),
    ])
    if (mode.value === 'show' || mode.value === 'edit') {
      const id = Number(route.params.id)
      if (Number.isSafeInteger(id) && id > 0) {
        current.value = await api.getVendorCredit(slug.value, id)
        if (mode.value === 'edit') {
          fillForm(current.value)
        }
      }
    }
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : t('vendorCreditsLoadFailed')
  } finally {
    loading.value = false
  }
}

function fillForm(credit: VendorCreditResult): void {
  formVendor.value = credit.contact_id
  formNewVendor.value = ''
  formNumber.value = credit.vendor_credit_no
  formDate.value = credit.vendor_credit_date
  formMemo.value = credit.memo
  formVendorMessage.value = credit.vendor_message
  formLines.value = credit.lines.map((line) => {
    nextLineKey += 1
    return purchaseLineFromResult(line, nextLineKey)
  })
  if (formLines.value.length === 0) {
    formLines.value = [blankLine()]
  }
}

function applyItem(line: LineDraft): void {
  if (!line.item_id) {
    return
  }
  const item = items.value.find((row) => row.id === line.item_id)
  if (!item) {
    return
  }
  line.account_id = item.expense_account_id ?? item.income_account_id ?? line.account_id
  line.description = item.description?.trim() || item.name
  line.unit_price = centsToDecimalString(item.default_price_cents ?? 0)
  const [primary, secondary] = usableDefaultTaxPair(
    item.default_tax_code_id, item.default_secondary_tax_code_id, taxCodes.value, 'purchase_only',
  )
  line.tax_code_id = primary
  line.secondary_tax_code_id = secondary
  line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
}

// Mirrors Laravel's selectContact/applyContactDefaults: the vendor's default
// purchase tax fills only lines whose tax code is still blank.
function selectVendor(): void {
  const vendor = vendors.value.find((row) => row.id === formVendor.value)
  const defaultTax = purchaseDefaultTaxCodeId(vendor?.default_tax_code_id, taxCodes.value)
  if (!defaultTax) return
  for (const line of formLines.value) {
    if (!line.tax_code_id) {
      line.tax_code_id = defaultTax
      line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
    }
  }
}

// Mirrors Laravel's lineAccountChanged: a blank line tax follows the account's
// active, purchase-usable default; an existing tax is never overwritten.
function selectLineAccount(line: LineDraft): void {
  if (!line.account_id || line.tax_code_id) return
  const account = accounts.value.find((row) => row.id === line.account_id)
  const defaultTax = purchaseDefaultTaxCodeId(account?.default_tax_code_id, taxCodes.value)
  if (defaultTax) {
    line.tax_code_id = defaultTax
    line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
  }
}

function addLine(): void {
  formLines.value.push(blankLine())
}

function removeLine(index: number): void {
  if (formLines.value.length <= 1) {
    return
  }
  formLines.value.splice(index, 1)
}

function linePayload(): VendorCreditLineInput[] | null {
  const lines: VendorCreditLineInput[] = []
  for (const line of formLines.value) {
    const built = buildPurchaseLine(line, { overrides: false, accountRequired: true, lineTax: false })
    if (!built.ok) {
      formError.value =
        built.error === 'account'
          ? t('purchaseOrdersLineAccountRequired')
          : built.error === 'unit_price'
            ? t('purchaseOrdersUnitPriceInvalid')
            : t('purchaseOrdersInvalidLine')
      return null
    }
    lines.push(built.line as VendorCreditLineInput)
  }
  return lines
}

async function save(): Promise<void> {
  if (loading.value || loadError.value) return
  busy.value = true
  formError.value = ''
  try {
    if (!formVendor.value && !formNewVendor.value.trim()) {
      formError.value = t('purchaseOrdersVendorRequired')
      return
    }
    const lines = linePayload()
    if (!lines) {
      return
    }
    const payload = {
      contact_id: formVendor.value ?? 0,
      ...(formNewVendor.value.trim() ? { new_contact_name: formNewVendor.value.trim() } : {}),
      vendor_credit_no: formNumber.value.trim() || undefined,
      vendor_credit_date: formDate.value,
      memo: formMemo.value,
      vendor_message: formVendorMessage.value,
      lines,
    }
    const saved =
      mode.value === 'edit' && current.value
        ? await api.updateVendorCredit(slug.value, current.value.id, payload)
        : await api.createVendorCredit(slug.value, payload)
    await router.push({
      name: 'vendor-credits-show',
      params: { company: slug.value, id: String(saved.id) },
    })
  } catch (error) {
    formError.value = error instanceof Error ? error.message : t('vendorCreditsSaveFailed')
  } finally {
    busy.value = false
  }
}

async function runAction(action: 'post' | 'void'): Promise<void> {
  if (!current.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  try {
    await withLease(slug.value, 'vendor_credits', current.value.record_id, async () => {
      current.value = await api.runVendorCreditAction(slug.value, current.value!.id, action)
      statusText.value = action === 'post' ? t('vendorCreditsPosted') : t('vendorCreditsVoided')
    })
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('vendorCreditsActionFailed')
  } finally {
    busy.value = false
  }
}

async function deleteCredit(): Promise<void> {
  if (!current.value || !window.confirm(t('vendorCreditsConfirmDelete'))) {
    return
  }
  busy.value = true
  try {
    await withLease(slug.value, 'vendor_credits', current.value.record_id, async () => {
      await api.deleteVendorCredit(slug.value, current.value!.id)
      await router.push({ name: 'vendor-credits', params: { company: slug.value } })
    })
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('vendorCreditsDeleteFailed')
  } finally {
    busy.value = false
  }
}

function openCreate(): void {
  void router.push({ name: 'vendor-credits-create', params: { company: slug.value } })
}

watch(
  () => route.fullPath,
  () => {
    if (route.name === 'vendor-credits-create') {
      formVendor.value = null
  formNewVendor.value = ''
      formNumber.value = ''
      formDate.value = todayDateString()
      formMemo.value = ''
      formVendorMessage.value = ''
      formLines.value = [blankLine()]
      current.value = null
    }
    if (route.name === 'vendor-credits-edit' || route.name === 'vendor-credits-show') {
      current.value = null
    }
    void load()
  },
)

onMounted(() => {
  void load()
})
</script>

<template>
  <AppShell>
    <RouterLink v-if="mode !== 'list'" :to="`/${slug}/vendor-credits`" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
      <UiIcon name="arrow-left" /> {{ t('vendorCreditsTitle') }}
    </RouterLink>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          <template v-if="mode === 'create'">{{ t('vendorCreditsNew') }}</template>
          <template v-else-if="mode === 'edit'">Edit vendor credit</template>
          <template v-else-if="mode === 'show'">Vendor credit {{ current?.vendor_credit_no }}</template>
          <template v-else>{{ t('vendorCreditsTitle') }}</template>
        </h1>
        <p v-if="mode === 'list'" class="mt-1 text-sm text-muted-foreground">{{ t('vendorCreditsIntro') }}</p>
      </div>
      <button
        v-if="mode === 'list'"
        type="button"
        data-testid="new-vendor-credit"
        class="ui-button ui-button-primary"
        @click="openCreate"
      >
        <UiIcon name="plus" />
        {{ t('vendorCreditsNew') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <form
      v-if="mode === 'create' || mode === 'edit'"
      class="mt-4"
      data-testid="vendor-credit-form"
      @submit.prevent="save"
    >
      <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
      <div class="mt-4 grid gap-4 md:grid-cols-2">
        <div>
          <label class="text-sm font-medium" for="vc-vendor">{{ t('vendorCreditsVendor') }}</label>
          <UiContactCombo
            id="vc-vendor"
            v-model="formVendor"
            data-testid="vendor-credit-vendor"
            class="mt-1"
            @update:model-value="selectVendor"
            :placeholder="t('purchaseOrdersVendorPlaceholder')"
            clearable
            :options="vendorChoices.map((option) => ({ value: option.id, label: option.display_name }))"
            allow-create
            @create="formNewVendor = $event"
          />
          <NewContactField v-model="formNewVendor" :selected="formVendor" :label="t('newVendorName')" testid="vendor-credit-new-vendor" :placeholder="t('newVendorPlaceholder')" />
        </div>
        <div>
          <label class="text-sm font-medium" for="vc-number">{{ t('vendorCreditsNumber') }}</label>
          <input
            id="vc-number"
            v-model="formNumber"
            data-testid="vendor-credit-number"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
            :placeholder="t('vendorCreditsNumberHint')"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="vc-date">{{ t('vendorCreditsDate') }}</label>
          <input
            id="vc-date"
            v-model="formDate"
            data-testid="vendor-credit-date"
            class="mt-1 ui-field px-3 py-2"
            type="date"
          />
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="vc-memo">{{ t('vendorCreditsMemo') }}</label>
          <input
            id="vc-memo"
            v-model="formMemo"
            data-testid="vendor-credit-memo"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="vc-vendor-message">{{ t('purchaseOrdersVendorMessage') }}</label>
          <input
            id="vc-vendor-message"
            v-model="formVendorMessage"
            data-testid="vendor-credit-vendor-message"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
      </div>

      <div class="ui-card mt-6">
        <table class="ui-table table-fixed text-sm [&_:is(th,td)]:px-2" @keydown.tab="tabToAddLine($event, addLine)">
          <caption class="sr-only">{{ t('documentLinesHeading') }}</caption>
          <thead class="hidden bg-muted lg:table-header-group">
            <tr>
              <th class="w-[11%]" scope="col">Item</th>
              <th scope="col">{{ t('documentLineDescription') }}</th>
              <th class="w-[12%]" scope="col">{{ t('documentLineAccount') }}</th>
              <th class="w-14 whitespace-nowrap text-right" scope="col">Qty</th>
              <th class="w-24 whitespace-nowrap text-right" scope="col">Unit cost</th>
              <th class="w-14 whitespace-nowrap text-right" scope="col">Disc %</th>
              <th class="w-[12%]" scope="col">{{ t('documentLineTax') }}</th>
              <th v-if="companyFeatures.enabled('features_classes')" class="w-[7.5%]" scope="col">{{ t('documentLineClass') }}</th>
              <th v-if="companyFeatures.enabled('features_locations')" class="w-[7.5%]" scope="col">{{ t('documentLineLocation') }}</th>
              <th class="w-22 whitespace-nowrap text-right" scope="col">{{ t('documentTotal') }}</th>
              <th class="w-10" scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <template v-for="(line, index) in formLines" :key="line.key">
              <tr data-line-editor-row class="block border-b border-border p-2 align-top lg:table-row lg:border-0 lg:p-0" data-testid="vendor-credit-line">
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Item</span>
                  <UiItemCombo
                      v-model="line.item_id"
                      data-testid="vendor-credit-line-item"
                      @update:model-value="applyItem(line)"
                      :aria-label="t('purchaseOrdersItem')"
                      :placeholder="t('purchaseOrdersItemPlaceholder')"
                      clearable
                      :options="items.map((option) => ({ value: option.id, label: option.name }))"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineDescription') }}</span>
                  <input
                      v-model="line.description"
                      data-testid="vendor-credit-line-description"
                      class="ui-field px-2 py-2 text-sm"
                      type="text"
                      :aria-label="t('documentLineDescription')"
                      :placeholder="t('documentLineDescription')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineAccount') }}</span>
                  <UiAccountCombo
                      v-model="line.account_id"
                      data-testid="vendor-credit-line-account"
                      :aria-label="t('documentLineAccount')"
                      @update:model-value="selectLineAccount(line)"
                      :placeholder="t('documentLineAccountPlaceholder')"
                      clearable
                      :options="selectableAccounts.map((option) => ({ value: option.id, label: `${option.code} · ${option.name}` }))"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineQuantity') }}</span>
                  <input
                      v-model="line.quantity"
                      data-testid="vendor-credit-line-quantity"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineQuantity')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineUnitPrice') }}</span>
                  <input
                      v-model="line.unit_price"
                      data-testid="vendor-credit-line-unit-price"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineUnitPrice')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Disc %</span>
                  <input v-model="line.discount_pct" class="ui-field px-2 py-2 text-right font-mono text-sm" type="text" inputmode="decimal" :aria-label="t('documentLineDiscountPct')" placeholder="0" data-testid="vendor-credit-line-discount-pct" />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineTax') }}</span>
                  <div class="space-y-1">
                    <UiTaxCombo
                        v-model="line.tax_code_id"
                        data-testid="vendor-credit-line-tax"
                        :aria-label="t('documentLineTax')"
                        :placeholder="t('documentLineTaxPlaceholder')"
                        clearable
                        :options="taxCodes.map((option) => ({ value: option.id, label: option.code || option.name }))"
                      />
                    <UiTaxCombo
                        v-model="line.secondary_tax_code_id"
                        data-testid="vendor-credit-line-secondary-tax"
                        :aria-label="t('documentLineSecondTax')"
                        :placeholder="t('documentLineSecondTax')"
                        clearable
                        :options="taxCodes.map((option) => ({ value: option.id, label: option.code || option.name }))"
                      />
                  </div>
                </td>
                <td v-if="companyFeatures.enabled('features_classes')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineClass') }}</span>
                  <select v-model.number="line.class_id" class="ui-field px-2 py-2 text-sm" :aria-label="t('documentLineClass')" data-testid="vendor-credit-line-class">
                      <option :value="null">{{ t('documentLineClass') }}: {{ t('documentLineNone') }}</option>
                      <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                    </select>
                </td>
                <td v-if="companyFeatures.enabled('features_locations')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineLocation') }}</span>
                  <select v-model.number="line.location_id" class="ui-field px-2 py-2 text-sm" :aria-label="t('documentLineLocation')" data-testid="vendor-credit-line-location">
                      <option :value="null">{{ t('documentLineLocation') }}: {{ t('documentLineNone') }}</option>
                      <option v-for="option in locations" :key="option.id" :value="option.id">{{ option.name }}</option>
                    </select>
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentTotal') }}</span>
                  <span class="block text-right font-mono tabular-nums whitespace-nowrap">{{ formatCents(purchaseLineAmounts(line, taxCodes).total) }}</span>
                </td>
                <td class="block lg:table-cell">
                  <button
                    type="button"
                    class="ui-button ui-button-ghost ui-button-icon"
                    data-testid="remove-vendor-credit-line"
                    :aria-label="t('documentRemoveLine')"
                    :disabled="formLines.length <= 1"
                    @click="removeLine(index)"
                  ><UiIcon name="trash" /></button>
                </td>
              </tr>
              <tr class="block lg:table-row">
                <td :colspan="9 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))" class="block lg:table-cell">
                  <label class="inline-flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                    {{ t('documentLineServiceDate') }}
                    <input v-model="line.service_date" class="rounded-lg border border-input bg-card text-foreground" type="date" data-testid="vendor-credit-line-service-date" />
                  </label>
                </td>
              </tr>
            </template>
          </tbody>
          <PurchaseTotals
            :columns-before-total="7 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))"
            v-bind="formTotals"
            test-id-prefix="vendor-credit"
          />
        </table>
      </div>

      <button
        type="button"
        data-testid="add-vendor-credit-line"
        class="mt-3 ui-button ui-button-ghost"
        @click="addLine"
      >
        <UiIcon name="plus" /> {{ t('documentAddLine') }}
      </button>

      <div class="mt-5 flex flex-wrap gap-2">
        <button
          type="submit"
          data-testid="save-vendor-credit"
          class="ui-button ui-button-primary"
          :disabled="busy"
        >
          {{ t('vendorCreditsSave') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-outline"
          @click="router.push({ name: 'vendor-credits', params: { company: slug } })"
        >
          {{ t('purchaseOrdersCancel') }}
        </button>
      </div>
    </form>

    <div v-if="mode === 'show' && current" class="mt-6 space-y-4" data-testid="vendor-credit-detail">
      <div class="rounded-lg border border-border bg-card p-5">
        <div class="flex flex-wrap items-start justify-between gap-4">
          <div>
            <p class="font-medium">{{ contactName(current.contact_id) }}</p>
            <p class="mt-1 text-sm text-muted-foreground">{{ current.vendor_credit_date }}</p>
            <p class="mt-2 text-sm font-medium" data-testid="vendor-credit-status">{{ statusLabel(current.status) }}</p>
          </div>
          <div class="flex flex-wrap gap-2">
            <DocumentPrintButton :company="slug" :path="`vendor-credits/${current.id}/print`" />
            <button
              v-if="current.status === 'draft'"
              type="button"
              data-testid="post-vendor-credit"
              class="ui-button ui-button-primary"
              :disabled="busy"
              @click="runAction('post')"
            >
              {{ t('vendorCreditsPost') }}
            </button>
            <button
              v-if="current.status === 'posted'"
              type="button"
              data-testid="void-vendor-credit"
              class="ui-button ui-button-outline"
              :disabled="busy"
              @click="runAction('void')"
            >
              {{ t('vendorCreditsVoid') }}
            </button>
            <button
              v-if="current.status !== 'void'"
              type="button"
              data-testid="edit-vendor-credit"
              class="ui-button ui-button-outline"
              @click="router.push({ name: 'vendor-credits-edit', params: { company: slug, id: String(current.id) } })"
            >
              {{ t('purchaseOrdersEdit') }}
            </button>
            <button
              v-if="current.status === 'draft'"
              type="button"
              data-testid="delete-vendor-credit"
              class="inline-flex h-10 items-center justify-center rounded-md border border-destructive px-4 text-sm font-medium text-destructive"
              :disabled="busy"
              @click="deleteCredit"
            >
              {{ t('purchaseOrdersDelete') }}
            </button>
          </div>
        </div>
        <p v-if="current.memo" class="mt-3 text-sm">{{ current.memo }}</p>
        <p v-if="current.journal_entry_id" class="mt-2 text-sm text-muted-foreground">
          {{ t('vendorCreditsJournalEntry') }} #{{ current.journal_entry_id }}
        </p>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('vendorCreditsApplyNote') }}</p>
      </div>

      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('documentLineDescription') }}</th>
              <th class="px-4 py-2 text-right">{{ t('purchaseOrdersQuantity') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentLineUnitPrice') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentSubtotal') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentTax') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentTotal') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in current.lines" :key="line.id" data-testid="vendor-credit-detail-line">
              <td class="px-4 py-2">{{ line.description }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ line.quantity }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_subtotal_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_tax_cents + line.secondary_tax_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
          <tfoot class="border-t border-border bg-muted">
            <tr>
              <td colspan="3" class="px-4 py-2 text-right font-medium">{{ t('documentTotal') }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(current.subtotal_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(current.tax_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono font-semibold whitespace-nowrap" data-testid="vendor-credit-detail-total">{{ formatCents(current.total_cents) }}</td>
            </tr>
          </tfoot>
        </table>
      </div>
      <AttachmentsPanel :slug="slug" document-type="vendor_credit" :document-id="current.id" />
    </div>

    <form v-if="mode === 'list'" class="mt-6 flex flex-col gap-2 sm:flex-row" @submit.prevent="applyCreditFilters">
      <input v-model="search" type="search" data-testid="vendor-credit-search" @input="searchOnInput" :placeholder="t('vendorCreditsSearchPlaceholder')" class="w-full max-w-md rounded-md border border-border bg-card px-3 py-2 text-sm" />
      <select v-model="statusFilter" data-testid="vendor-credit-status-filter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" @change="applyCreditFilters">
        <option value="">{{ t('vendorCreditsAllStatuses') }}</option>
        <option value="draft">{{ t('vendorCreditsStatusDraft') }}</option>
        <option value="posted">{{ t('vendorCreditsStatusPosted') }}</option>
        <option value="void">{{ t('vendorCreditsStatusVoid') }}</option>
      </select>
      <button type="submit" class="ui-button ui-button-outline"><UiIcon name="magnifying-glass" /> Search</button>
    </form>

    <div v-if="mode === 'list' && !loading" class="mt-4 space-y-3 lg:hidden">
      <UiDocumentListCard
        v-for="credit in credits"
        :key="credit.id"
        :to="{ name: 'vendor-credits-show', params: { company: slug, id: credit.id } }"
        :number="credit.vendor_credit_no"
        :name="contactName(credit.contact_id)"
        :date="credit.vendor_credit_date"
        :total="formatCents(credit.total_cents)"
        data-testid="vendor-credit-card"
      >
        <UiBadge :tone="credit.status === 'draft' ? 'warning' : credit.status === 'posted' ? 'info' : 'neutral'">{{ statusLabel(credit.status) }}</UiBadge>
      </UiDocumentListCard>
      <p v-if="!credits.length" class="py-8 text-center text-sm text-muted-foreground">{{ t('vendorCreditsEmpty') }}</p>
    </div>

    <div v-if="mode === 'list'" class="ui-card mt-4 hidden overflow-x-auto lg:block">
      <table class="ui-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 text-left">{{ t('vendorCreditsDate') }}</th>
            <th class="px-4 py-2 text-left">{{ t('vendorCreditsNumber') }}</th>
            <th class="px-4 py-2 text-left">{{ t('vendorCreditsVendor') }}</th>
            <th class="px-4 py-2 text-right">{{ t('documentTotal') }}</th>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersStatus') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="credit in credits" :key="credit.id" data-testid="vendor-credit-row">
            <td class="px-4 py-2 whitespace-nowrap">{{ credit.vendor_credit_date }}</td>
            <td class="px-4 py-2 font-mono">
              <RouterLink
                :to="{ name: 'vendor-credits-show', params: { company: slug, id: String(credit.id) } }"
                class="whitespace-nowrap underline"
              >{{ credit.vendor_credit_no }}</RouterLink>
            </td>
            <td class="px-4 py-2">{{ contactName(credit.contact_id) }}</td>
            <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(credit.total_cents) }}</td>
            <td><UiBadge :tone="credit.status === 'draft' ? 'warning' : credit.status === 'posted' ? 'info' : 'neutral'">{{ statusLabel(credit.status) }}</UiBadge></td>
          </tr>
          <tr v-if="!loading && credits.length === 0">
            <td colspan="5" class="px-4 py-6 text-center text-muted-foreground">{{ t('vendorCreditsEmpty') }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="mode === 'list' && listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="vendor-credit-pagination">
      <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page <= 1 || busy" data-testid="vendor-credit-previous" @click="changeCreditPage(listMeta.page - 1)">{{ t('vendorCreditsPrevious') }}</button>
      <span class="text-muted-foreground">{{ t('vendorCreditsPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
      <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="vendor-credit-next" @click="changeCreditPage(listMeta.page + 1)">{{ t('vendorCreditsNext') }}</button>
    </div>

    <div v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('loading') }}</div>
  </AppShell>
</template>
