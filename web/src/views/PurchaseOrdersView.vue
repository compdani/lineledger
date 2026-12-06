<script setup lang="ts">
import { billStatusTone, documentStatusLabel } from '@/format'
import { tabToAddLine } from '@/documents/lineEditor'
import PurchaseTotals from '@/documents/PurchaseTotals.vue'
import { useLiveSearch } from '@/documents/liveSearch'
import UiDocumentListCard from '@/components/ui/UiDocumentListCard.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiActionMenu from '@/components/ui/UiActionMenu.vue'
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
  type PurchaseOrderLineInput,
  type PurchaseOrderResult,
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
const references = props.references ?? formReferenceOptions('purchase-orders', () => route.params.id)
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const mode = computed(() => {
  switch (route.name) {
    case 'purchase-orders-create':
      return 'create'
    case 'purchase-orders-edit':
      return 'edit'
    case 'purchase-orders-show':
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

const orders = ref<PurchaseOrderResult[]>([])
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

function purchaseOrderQuery(): Record<string, string> {
  return {
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

async function loadOrderList(): Promise<void> {
  const response = await api.listPurchaseOrders(slug.value, statusFilter.value || undefined, {
    q: search.value.trim() || undefined,
    page: listPage.value,
    per_page: 25,
  })
  orders.value = response.items
  listMeta.value = response.meta ?? null
}

const searchOnInput = useLiveSearch(() => {
  if (mode.value === 'list') applyOrderFilters()
})

function applyOrderFilters(): void {
  void changeOrderPage(1)
}

async function changeOrderPage(page: number): Promise<void> {
  listPage.value = Math.max(1, page)
  await router.replace({ query: purchaseOrderQuery() })
  busy.value = true
  errorText.value = ''
  try {
    await loadOrderList()
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('purchaseOrdersLoadFailed')
  } finally {
    busy.value = false
  }
}

const vendors = ref<FormContactOption[]>([])
const accounts = ref<FormAccountOption[]>([])
const taxCodes = ref<NamedRow[]>([])
const items = ref<NamedRow[]>([])
const terms = ref<NamedRow[]>([])
const classes = ref<NamedRow[]>([])
const locations = ref<NamedRow[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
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
const formExpected = ref('')
const formTerms = ref<number | null>(null)
const formMemo = ref('')
const formVendorMessage = ref('')
const formShipTo = ref('')
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')

const current = ref<PurchaseOrderResult | null>(null)
const receiving = ref(false)
const receiveQty = ref<Record<number, string>>({})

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

function orderStatusLabel(status: string) {
  if (status === 'open') return t('purchaseOrdersStatusOpen')
  if (status === 'partial') return t('purchaseOrdersStatusPartial')
  if (status === 'closed') return t('purchaseOrdersStatusClosed')
  if (status === 'cancelled') return t('purchaseOrdersStatusCancelled')
  return status || '—'
}

const statusLabel = computed(() => orderStatusLabel(current.value?.status ?? ''))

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
    const [orderList, vendorList, accountList] = await Promise.all([
      api.listPurchaseOrders(slug.value, statusFilter.value || undefined, { q: search.value.trim() || undefined, page: listPage.value, per_page: 25 }),
      (props.contacts ? listAllContacts(directory, slug.value, { role: 'vendor' }) : formContactOptions(slug.value, 'purchase-orders', route.params.id)),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'purchase-orders', route.params.id)),
    ])
    orders.value = orderList.items
    listMeta.value = orderList.meta ?? null
    vendors.value = vendorList
    accounts.value = accountList
    await Promise.all([
      loadReference<NamedRow>('tax-codes', taxCodes),
      loadReference<NamedRow>('items', items),
      loadReference<NamedRow>('payment-terms', terms),
      loadReference<NamedRow>('classifications', classes),
      loadReference<NamedRow>('locations', locations),
    ])
    if (mode.value === 'show' || mode.value === 'edit') {
      const id = Number(route.params.id)
      if (Number.isSafeInteger(id) && id > 0) {
        current.value = await api.getPurchaseOrder(slug.value, id)
        if (mode.value === 'edit') {
          fillForm(current.value)
        }
      }
    }
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : t('purchaseOrdersLoadFailed')
  } finally {
    loading.value = false
  }
}

function fillForm(order: PurchaseOrderResult): void {
  formVendor.value = order.contact_id
  formNewVendor.value = ''
  formNumber.value = order.po_no
  formDate.value = order.po_date
  formExpected.value = order.expected_date ?? ''
  formTerms.value = order.terms_id ?? null
  formMemo.value = order.memo
  formVendorMessage.value = order.vendor_message
  formShipTo.value = order.ship_to
  formLines.value = order.lines.map((line) => {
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
// terms replace the current terms, and the vendor's default purchase tax fills
// only lines whose tax code is still blank.
function selectVendor(): void {
  const vendor = vendors.value.find((row) => row.id === formVendor.value)
  if (!vendor) return
  if (vendor.default_terms_id) {
    formTerms.value = vendor.default_terms_id
  }
  const defaultTax = purchaseDefaultTaxCodeId(vendor.default_tax_code_id, taxCodes.value)
  if (defaultTax) {
    for (const line of formLines.value) {
      if (!line.tax_code_id) {
        line.tax_code_id = defaultTax
        line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
      }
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

function linePayload(): PurchaseOrderLineInput[] | null {
  const lines: PurchaseOrderLineInput[] = []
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
    lines.push(built.line as PurchaseOrderLineInput)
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
      po_no: formNumber.value.trim() || undefined,
      po_date: formDate.value,
      expected_date: formExpected.value || undefined,
      terms_id: formTerms.value ?? undefined,
      memo: formMemo.value,
      vendor_message: formVendorMessage.value,
      ship_to: formShipTo.value,
      lines,
    }
    const saved =
      mode.value === 'edit' && current.value
        ? await api.updatePurchaseOrder(slug.value, current.value.id, payload)
        : await api.createPurchaseOrder(slug.value, payload)
    await router.push({
      name: 'purchase-orders-show',
      params: { company: slug.value, id: String(saved.id) },
    })
  } catch (error) {
    formError.value = error instanceof Error ? error.message : t('purchaseOrdersSaveFailed')
  } finally {
    busy.value = false
  }
}

function startReceive(): void {
  receiveQty.value = {}
  if (current.value) {
    for (const line of current.value.lines) {
      const back = Number(line.qty_backordered)
      if (back > 0) {
        receiveQty.value[line.id] = String(back)
      }
    }
  }
  receiving.value = true
}

async function receive(): Promise<void> {
  if (!current.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  try {
    const lines = Object.entries(receiveQty.value)
      .map(([id, quantity]) => ({ line_id: Number(id), quantity: quantity.trim() }))
      .filter((line) => Number.isFinite(line.line_id) && Number(line.quantity) > 0)
    if (lines.length === 0) {
      errorText.value = t('purchaseOrdersReceiveSelectLine')
      return
    }
    await withLease(slug.value, 'purchase_orders', current.value.record_id, async () => {
      const bill = await api.receivePurchaseOrder(slug.value, current.value!.id, lines)
      statusText.value = t('purchaseOrdersReceived', { no: bill.bill_no })
      await router.push({ name: 'purchases-bills', params: { company: slug.value } })
    })
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('purchaseOrdersReceiveFailed')
  } finally {
    busy.value = false
  }
}

async function cancelOrder(): Promise<void> {
  if (!current.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  try {
    await withLease(slug.value, 'purchase_orders', current.value.record_id, async () => {
      current.value = await api.runPurchaseOrderAction(slug.value, current.value!.id, 'cancel')
      statusText.value = t('purchaseOrdersCancelled')
    })
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('purchaseOrdersCancelFailed')
  } finally {
    busy.value = false
  }
}

async function deleteOrder(): Promise<void> {
  if (!current.value || !window.confirm(t('purchaseOrdersConfirmDelete'))) {
    return
  }
  busy.value = true
  try {
    await withLease(slug.value, 'purchase_orders', current.value.record_id, async () => {
      await api.deletePurchaseOrder(slug.value, current.value!.id)
      await router.push({ name: 'purchase-orders', params: { company: slug.value } })
    })
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : t('purchaseOrdersDeleteFailed')
  } finally {
    busy.value = false
  }
}

function filterOrders(status: string): void {
  statusFilter.value = status
  applyOrderFilters()
}

function openCreate(): void {
  void router.push({ name: 'purchase-orders-create', params: { company: slug.value } })
}

watch(
  () => route.fullPath,
  () => {
    if (route.name === 'purchase-orders-create') {
      formVendor.value = null
  formNewVendor.value = ''
      formNumber.value = ''
      formDate.value = todayDateString()
      formExpected.value = ''
      formTerms.value = null
      formMemo.value = ''
      formVendorMessage.value = ''
      formShipTo.value = ''
      formLines.value = [blankLine()]
      current.value = null
    }
    if (route.name === 'purchase-orders-edit' || route.name === 'purchase-orders-show') {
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
    <RouterLink v-if="mode !== 'list'" :to="`/${slug}/purchase-orders`" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
      <UiIcon name="arrow-left" /> {{ t('purchaseOrdersTitle') }}
    </RouterLink>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          <template v-if="mode === 'create'">{{ t('purchaseOrdersNew') }}</template>
          <template v-else-if="mode === 'edit'">Edit purchase order</template>
          <template v-else-if="mode === 'show'">Purchase Order {{ current?.po_no }}</template>
          <template v-else>{{ t('purchaseOrdersTitle') }}</template>
        </h1>
        <p v-if="mode === 'list'" class="mt-1 text-sm text-muted-foreground">{{ t('purchaseOrdersIntro') }}</p>
      </div>
      <button
        v-if="mode === 'list'"
        type="button"
        data-testid="new-purchase-order"
        class="ui-button ui-button-primary"
        @click="openCreate"
      >
        <UiIcon name="plus" />
        {{ t('purchaseOrdersNew') }}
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
      data-testid="purchase-order-form"
      @submit.prevent="save"
    >
      <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
      <div class="mt-4 grid gap-4 md:grid-cols-2">
        <div>
          <label class="text-sm font-medium" for="po-vendor">{{ t('purchaseOrdersVendor') }}</label>
          <UiContactCombo
            id="po-vendor"
            v-model="formVendor"
            data-testid="purchase-order-vendor"
            class="mt-1"
            @update:model-value="selectVendor"
            :placeholder="t('purchaseOrdersVendorPlaceholder')"
            clearable
            :options="vendorChoices.map((option) => ({ value: option.id, label: option.display_name }))"
            allow-create
            @create="formNewVendor = $event"
          />
          <NewContactField v-model="formNewVendor" :selected="formVendor" :label="t('newVendorName')" testid="purchase-order-new-vendor" :placeholder="t('newVendorPlaceholder')" />
        </div>
        <div>
          <label class="text-sm font-medium" for="po-number">{{ t('purchaseOrdersNumber') }}</label>
          <input
            id="po-number"
            v-model="formNumber"
            data-testid="purchase-order-number"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
            :placeholder="t('purchaseOrdersNumberHint')"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="po-date">{{ t('purchaseOrdersDate') }}</label>
          <input
            id="po-date"
            v-model="formDate"
            data-testid="purchase-order-date"
            class="mt-1 ui-field px-3 py-2"
            type="date"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="po-expected">{{ t('purchaseOrdersExpected') }}</label>
          <input
            id="po-expected"
            v-model="formExpected"
            data-testid="purchase-order-expected"
            class="mt-1 ui-field px-3 py-2"
            type="date"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="po-terms">{{ t('purchaseOrdersTerms') }}</label>
          <select
            id="po-terms"
            v-model.number="formTerms"
            data-testid="purchase-order-terms"
            class="mt-1 ui-field px-3 py-2"
          >
            <option :value="null">{{ t('purchaseOrdersTermsNone') }}</option>
            <option v-for="term in terms" :key="term.id" :value="term.id">{{ term.name }}</option>
          </select>
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="po-ship-to">{{ t('purchaseOrdersShipTo') }}</label>
          <input
            id="po-ship-to"
            v-model="formShipTo"
            data-testid="purchase-order-ship-to"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="po-memo">{{ t('purchaseOrdersMemo') }}</label>
          <input
            id="po-memo"
            v-model="formMemo"
            data-testid="purchase-order-memo"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="po-vendor-message">{{ t('purchaseOrdersVendorMessage') }}</label>
          <input
            id="po-vendor-message"
            v-model="formVendorMessage"
            data-testid="purchase-order-vendor-message"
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
              <tr data-line-editor-row class="block border-b border-border p-2 align-top lg:table-row lg:border-0 lg:p-0" data-testid="purchase-order-line">
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Item</span>
                  <UiItemCombo
                      v-model="line.item_id"
                      data-testid="purchase-order-line-item"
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
                      data-testid="purchase-order-line-description"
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
                      data-testid="purchase-order-line-account"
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
                      data-testid="purchase-order-line-quantity"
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
                      data-testid="purchase-order-line-unit-price"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineUnitPrice')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Disc %</span>
                  <input v-model="line.discount_pct" class="ui-field px-2 py-2 text-right font-mono text-sm" type="text" inputmode="decimal" :aria-label="t('documentLineDiscountPct')" placeholder="0" data-testid="purchase-order-line-discount-pct" />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineTax') }}</span>
                  <div class="space-y-1">
                    <UiTaxCombo
                        v-model="line.tax_code_id"
                        data-testid="purchase-order-line-tax"
                        :aria-label="t('documentLineTax')"
                        :placeholder="t('documentLineTaxPlaceholder')"
                        clearable
                        :options="taxCodes.map((option) => ({ value: option.id, label: option.code || option.name }))"
                      />
                    <UiTaxCombo
                        v-model="line.secondary_tax_code_id"
                        data-testid="purchase-order-line-secondary-tax"
                        :aria-label="t('documentLineSecondTax')"
                        :placeholder="t('documentLineSecondTax')"
                        clearable
                        :options="taxCodes.map((option) => ({ value: option.id, label: option.code || option.name }))"
                      />
                  </div>
                </td>
                <td v-if="companyFeatures.enabled('features_classes')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineClass') }}</span>
                  <select v-model.number="line.class_id" class="ui-field px-2 py-2 text-sm" :aria-label="t('documentLineClass')" data-testid="purchase-order-line-class">
                      <option :value="null">{{ t('documentLineClass') }}: {{ t('documentLineNone') }}</option>
                      <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                    </select>
                </td>
                <td v-if="companyFeatures.enabled('features_locations')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineLocation') }}</span>
                  <select v-model.number="line.location_id" class="ui-field px-2 py-2 text-sm" :aria-label="t('documentLineLocation')" data-testid="purchase-order-line-location">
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
                    data-testid="remove-purchase-order-line"
                    :aria-label="t('documentRemoveLine')"
                    :disabled="formLines.length <= 1"
                    @click="removeLine(index)"
                  ><UiIcon name="trash" /></button>
                </td>
              </tr>
            </template>
          </tbody>
          <PurchaseTotals
            :columns-before-total="7 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))"
            v-bind="formTotals"
            test-id-prefix="purchase-order"
          />
        </table>
      </div>

      <button
        type="button"
        data-testid="add-purchase-order-line"
        class="mt-3 ui-button ui-button-ghost"
        @click="addLine"
      >
        <UiIcon name="plus" /> {{ t('documentAddLine') }}
      </button>

      <div class="mt-5 flex flex-wrap gap-2">
        <button
          type="submit"
          data-testid="save-purchase-order"
          class="ui-button ui-button-primary"
          :disabled="busy"
        >
          {{ t('purchaseOrdersSave') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-outline"
          @click="router.push({ name: 'purchase-orders', params: { company: slug } })"
        >
          {{ t('purchaseOrdersCancel') }}
        </button>
      </div>
    </form>

    <div v-if="mode === 'show' && current" class="mt-6 space-y-4" data-testid="purchase-order-detail">
      <div class="rounded-lg border border-border bg-card p-5">
        <div class="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
          <div class="min-w-0">
            <p class="font-medium [overflow-wrap:anywhere]">{{ contactName(current.contact_id) }}</p>
            <p class="mt-1 text-sm text-muted-foreground">
              {{ current.po_date }}
              <span v-if="current.expected_date"> · {{ t('purchaseOrdersExpected') }} {{ current.expected_date }}</span>
            </p>
            <p class="mt-2 text-sm font-medium" data-testid="purchase-order-status">{{ statusLabel }}</p>
          </div>
          <div class="flex shrink-0 items-center gap-2 self-end sm:self-start">
            <button
              v-if="current.status === 'open' || current.status === 'partial'"
              type="button"
              data-testid="receive-purchase-order"
              class="ui-button ui-button-primary"
              @click="startReceive"
            >
              {{ t('purchaseOrdersCreateBill') }}
            </button>
            <UiActionMenu label="Purchase order actions" caption="Actions" data-testid="purchase-order-actions-menu" v-slot="{ close }">
              <DocumentPrintButton menu-item :company="slug" :path="`purchase-orders/${current.id}/print`" />
              <RouterLink
                v-if="current.status === 'open'"
                data-testid="edit-purchase-order"
                class="ui-menu-item"
                :to="{ name: 'purchase-orders-edit', params: { company: slug, id: String(current.id) } }"
                @click="close"
              >{{ t('purchaseOrdersEdit') }}</RouterLink>
              <button
                v-if="current.status === 'open' || current.status === 'partial'"
                type="button"
                data-testid="cancel-purchase-order"
                class="ui-menu-item text-destructive"
                :disabled="busy"
                @click="close(); cancelOrder()"
              >{{ t('purchaseOrdersCancelOrder') }}</button>
              <button
                v-if="current.status === 'open'"
                type="button"
                data-testid="delete-purchase-order"
                class="ui-menu-item text-destructive"
                :disabled="busy"
                @click="close(); deleteOrder()"
              >{{ t('purchaseOrdersDelete') }}</button>
            </UiActionMenu>
          </div>
        </div>
        <p v-if="current.ship_to" class="mt-1 text-sm text-muted-foreground">{{ t('purchaseOrdersShipTo') }}: {{ current.ship_to }}</p>
      </div>

      <div v-if="receiving" class="rounded-lg border border-border bg-card p-5" data-testid="purchase-order-receiving">
        <h3 class="text-sm font-semibold">{{ t('purchaseOrdersReceiveHeading') }}</h3>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('purchaseOrdersReceiveIntro') }}</p>
        <div class="ui-card mt-3 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted">
              <tr>
                <th scope="col">Description</th>
                <th scope="col" class="text-right">Ordered</th>
                <th scope="col" class="text-right">Billed</th>
                <th scope="col" class="text-right">Backordered</th>
                <th scope="col" class="w-32 text-right">Bill now</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="line in current.lines" :key="line.id">
                <td>{{ line.description }}</td>
                <td class="whitespace-nowrap text-right font-mono">{{ line.quantity }}</td>
                <td class="whitespace-nowrap text-right font-mono">{{ line.qty_billed }}</td>
                <td class="whitespace-nowrap text-right font-mono">{{ line.qty_backordered }}</td>
                <td>
                  <input
                    v-if="Number(line.qty_backordered) > 0"
                    v-model="receiveQty[line.id]"
                    data-testid="receive-quantity"
                    class="ui-field min-w-20 px-2 py-2 text-right font-mono"
                    :aria-label="`Bill quantity for ${line.description}`"
                    type="text"
                    inputmode="decimal"
                  />
                  <span v-else class="block text-right text-muted-foreground">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="mt-4 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="confirm-receive"
            class="ui-button ui-button-primary"
            :disabled="busy"
            @click="receive"
          >
            {{ t('purchaseOrdersReceiveCreate') }}
          </button>
          <button
            type="button"
            class="ui-button ui-button-outline"
            @click="receiving = false"
          >
            {{ t('purchaseOrdersCancel') }}
          </button>
        </div>
      </div>

      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('documentLineDescription') }}</th>
              <th class="px-4 py-2 text-right">{{ t('purchaseOrdersQuantity') }}</th>
              <th class="px-4 py-2 text-right">{{ t('purchaseOrdersBilled') }}</th>
              <th class="px-4 py-2 text-right">{{ t('purchaseOrdersBackordered') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentLineUnitPrice') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentSubtotal') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentTax') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentTotal') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in current.lines" :key="line.id" data-testid="purchase-order-detail-line">
              <td class="px-4 py-2">{{ line.description }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ line.quantity }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ line.qty_billed }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ line.qty_backordered }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_subtotal_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_tax_cents + line.secondary_tax_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
          <tfoot class="border-t border-border bg-muted">
            <tr>
              <td colspan="5" class="px-4 py-2 text-right font-medium">{{ t('documentTotal') }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(current.subtotal_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(current.tax_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono font-semibold whitespace-nowrap" data-testid="purchase-order-detail-total">{{ formatCents(current.total_cents) }}</td>
            </tr>
          </tfoot>
        </table>
      </div>
      <section v-if="current.bills?.length" aria-label="Bills">
        <h2 class="mb-3 text-lg font-semibold">Bills</h2>
        <div class="ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted">
              <tr><th scope="col">Bill #</th><th scope="col">Date</th><th scope="col" class="text-right">Total</th><th scope="col">Status</th></tr>
            </thead>
            <tbody>
              <tr v-for="bill in current.bills" :key="bill.id" data-testid="linked-bill-row">
                <td class="whitespace-nowrap font-mono"><RouterLink :to="`/${slug}/purchases/bills/${bill.id}`" class="underline">{{ bill.bill_no }}</RouterLink></td>
                <td class="whitespace-nowrap">{{ bill.bill_date }}</td>
                <td class="whitespace-nowrap text-right font-mono tabular-nums">{{ formatCents(bill.total_cents) }}</td>
                <td><UiBadge :tone="billStatusTone(bill.status)">{{ documentStatusLabel(bill.status) }}</UiBadge></td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <p v-if="current.vendor_message" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ current.vendor_message }}</p>
      <p v-if="current.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ current.memo }}</p>
      <AttachmentsPanel :slug="slug" document-type="purchase_order" :document-id="current.id" />
    </div>

    <form v-if="mode === 'list'" class="mt-4 flex flex-wrap items-center gap-3" @submit.prevent="applyOrderFilters">
      <input v-model="search" type="search" data-testid="purchase-order-search" @input="searchOnInput" :placeholder="t('purchaseOrdersSearchPlaceholder')" :aria-label="t('purchaseOrdersSearchPlaceholder')" class="ui-field max-w-md" />
      <select :value="statusFilter" aria-label="Status" data-testid="purchase-order-status-tabs" @change="filterOrders(($event.target as HTMLSelectElement).value)">
        <option value="">{{ t('purchaseOrdersAll') }}</option>
        <option value="open">{{ t('purchaseOrdersStatusOpen') }}</option>
        <option value="partial">{{ t('purchaseOrdersStatusPartial') }}</option>
        <option value="closed">{{ t('purchaseOrdersStatusClosed') }}</option>
        <option value="cancelled">{{ t('purchaseOrdersStatusCancelled') }}</option>
      </select>
      <button type="submit" class="ui-button ui-button-outline"><UiIcon name="magnifying-glass" /> Search</button>
    </form>

    <div v-if="mode === 'list' && !loading" class="mt-4 space-y-3 lg:hidden">
      <UiDocumentListCard
        v-for="order in orders"
        :key="order.id"
        :to="{ name: 'purchase-orders-show', params: { company: slug, id: order.id } }"
        :number="order.po_no"
        :name="contactName(order.contact_id)"
        :date="order.po_date"
        :total="formatCents(order.total_cents)"
        data-testid="purchase-order-card"
      >
        <UiBadge :tone="order.status === 'open' ? 'info' : order.status === 'partial' ? 'warning' : order.status === 'closed' ? 'positive' : 'neutral'">{{ orderStatusLabel(order.status) }}</UiBadge>
      </UiDocumentListCard>
      <p v-if="!orders.length" class="py-8 text-center text-sm text-muted-foreground">{{ t('purchaseOrdersEmpty') }}</p>
    </div>

    <div v-if="mode === 'list'" class="ui-card mt-4 hidden overflow-x-auto lg:block">
      <table class="ui-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersDate') }}</th>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersNumber') }}</th>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersVendor') }}</th>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersExpected') }}</th>
            <th class="px-4 py-2 text-right">{{ t('documentTotal') }}</th>
            <th class="px-4 py-2 text-left">{{ t('purchaseOrdersStatus') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="order in orders" :key="order.id" data-testid="purchase-order-row">
            <td class="px-4 py-2 whitespace-nowrap">{{ order.po_date }}</td>
            <td class="px-4 py-2 font-mono">
              <RouterLink
                :to="{ name: 'purchase-orders-show', params: { company: slug, id: String(order.id) } }"
                class="whitespace-nowrap underline"
              >{{ order.po_no }}</RouterLink>
            </td>
            <td class="px-4 py-2">{{ contactName(order.contact_id) }}</td>
            <td class="px-4 py-2 whitespace-nowrap">{{ order.expected_date || '—' }}</td>
            <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatCents(order.total_cents) }}</td>
            <td><UiBadge :tone="order.status === 'open' ? 'info' : order.status === 'partial' ? 'warning' : order.status === 'closed' ? 'positive' : 'neutral'">{{ orderStatusLabel(order.status) }}</UiBadge></td>
          </tr>
          <tr v-if="!loading && orders.length === 0">
            <td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('purchaseOrdersEmpty') }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="mode === 'list' && listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="purchase-order-pagination">
      <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page <= 1 || busy" data-testid="purchase-order-previous" @click="changeOrderPage(listMeta.page - 1)">{{ t('purchaseOrdersPrevious') }}</button>
      <span class="text-muted-foreground">{{ t('purchaseOrdersPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
      <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-60" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="purchase-order-next" @click="changeOrderPage(listMeta.page + 1)">{{ t('purchaseOrdersNext') }}</button>
    </div>

    <div v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('loading') }}</div>
  </AppShell>
</template>
