<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import { CompanyApiError } from '@/companies/api'
import {
  invoiceSettingsApi,
  type InvoiceSettings,
  type InvoiceSettingsApi,
} from '@/companies/invoiceSettings'
import { editLocks, type EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'

const props = defineProps<{
  api?: InvoiceSettingsApi
  locks?: EditLocksApi
}>()

const api = props.api ?? invoiceSettingsApi
const { t } = useI18n()
const route = useRoute()
const slug = computed(() => String(route.params.company ?? ''))
const lock = useServerEditLock({ locks: props.locks ?? editLocks })

const settings = ref<InvoiceSettings | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const fieldErrors = ref<Record<string, string[]>>({})

const form = reactive({
  defaultSalesAccountId: null as number | null,
  showLogo: true,
  showCompanyName: true,
  showLegalName: false,
  showCompanyAddress: true,
  showCompanyPhone: true,
  showCompanyEmail: false,
  showCompanyWebsite: false,
  showTaxNumber: true,
  showItemColumn: true,
  showQtyColumn: true,
  showTaxColumn: false,
  showServiceDateColumn: false,
  hideZeroQtyLines: false,
  showTemplate: true,
  taxNumber: '',
  footerMessage: '',
  emailFromName: '',
  emailFromAddress: '',
  emailDefaultMessage: '',
  paymentInstructions: '',
  statementOpenKeys: ['memo', 'due_date', 'original'] as string[],
  statementActivityKeys: ['type', 'memo'] as string[],
})

const canWrite = computed(() => settings.value?.can_edit !== false && !lock.blocked.value)

function errorFor(field: string): string {
  return fieldErrors.value[field]?.[0] ?? ''
}

function apply(next: InvoiceSettings): void {
  settings.value = next
  form.defaultSalesAccountId = next.default_sales_account_id
  form.showLogo = next.show_logo
  form.showCompanyName = next.show_company_name
  form.showLegalName = next.show_legal_name
  form.showCompanyAddress = next.show_company_address
  form.showCompanyPhone = next.show_company_phone
  form.showCompanyEmail = next.show_company_email
  form.showCompanyWebsite = next.show_company_website
  form.showTaxNumber = next.show_tax_number
  form.showItemColumn = next.show_item_column
  form.showQtyColumn = next.show_qty_column
  form.showTaxColumn = next.show_tax_column
  form.showServiceDateColumn = next.show_service_date_column
  form.hideZeroQtyLines = next.hide_zero_qty_lines
  form.showTemplate = next.show_template
  form.taxNumber = next.tax_number
  form.footerMessage = next.footer_message
  form.emailFromName = next.email_from_name
  form.emailFromAddress = next.email_from_address
  form.emailDefaultMessage = next.email_default_message
  form.paymentInstructions = next.payment_instructions
  form.statementOpenKeys = next.statement_columns?.['open-invoices'] ?? ['memo', 'due_date', 'original']
  form.statementActivityKeys = next.statement_columns?.activity ?? ['type', 'memo']
}

async function load(): Promise<void> {
  if (!slug.value) return
  loading.value = true
  loadError.value = ''
  try {
    const loaded = await api.get(slug.value)
    apply(loaded)
    if (loaded.can_edit) {
      await lock.begin(slug.value, 'companies', loaded.company_id)
    }
  } catch (err) {
    settings.value = null
    await lock.release()
    loadError.value = err instanceof CompanyApiError ? t('invoiceSettingsLoadFailed') : t('unexpected')
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  if (!settings.value || settings.value.can_edit === false || lock.blocked.value) return
  errorText.value = ''
  statusText.value = ''
  fieldErrors.value = {}
  busy.value = true
  try {
    const saved = await api.update(
      slug.value,
      {
        default_sales_account_id: form.defaultSalesAccountId,
        show_logo: form.showLogo,
        show_company_name: form.showCompanyName,
        show_legal_name: form.showLegalName,
        show_company_address: form.showCompanyAddress,
        show_company_phone: form.showCompanyPhone,
        show_company_email: form.showCompanyEmail,
        show_company_website: form.showCompanyWebsite,
        show_tax_number: form.showTaxNumber,
        show_item_column: form.showItemColumn,
        show_qty_column: form.showQtyColumn,
        show_tax_column: form.showTaxColumn,
        show_service_date_column: form.showServiceDateColumn,
        hide_zero_qty_lines: form.hideZeroQtyLines,
        show_template: form.showTemplate,
        tax_number: form.taxNumber,
        footer_message: form.footerMessage,
        email_from_name: form.emailFromName,
        email_from_address: form.emailFromAddress,
        email_default_message: form.emailDefaultMessage,
        payment_instructions: form.paymentInstructions,
        statement_columns: {
          'open-invoices': form.statementOpenKeys,
          activity: form.statementActivityKeys,
        },
        expected_updated: settings.value.updated,
      },
      lock.credentials.value,
    )
    apply(saved)
    statusText.value = t('invoiceSettingsSaved')
  } catch (err) {
    if (err instanceof CompanyApiError && err.status === 422) {
      fieldErrors.value = err.fields
      errorText.value = t('invoiceSettingsInvalid')
    } else if (err instanceof CompanyApiError && err.status === 409) {
      errorText.value = t('invoiceSettingsChanged')
      await load()
    } else if (err instanceof CompanyApiError && err.status === 423) {
      errorText.value = t('invoiceSettingsLocked')
      await lock.begin(slug.value, 'companies', settings.value.company_id)
    } else {
      errorText.value = t('invoiceSettingsSaveFailed')
    }
  } finally {
    busy.value = false
  }
}

async function takeOver(): Promise<void> {
  if (!settings.value) return
  if (await lock.takeOver(slug.value, 'companies', settings.value.company_id)) {
    errorText.value = ''
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <div class="max-w-2xl">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 class="text-base font-semibold">{{ t('invoiceSettingsTitle') }}</h2>
          <p class="mt-1 text-sm text-muted-foreground">{{ t('invoiceSettingsIntro') }}</p>
        </div>
        <RouterLink :to="`/${slug}/settings/lists/form-styles`" class="ui-button ui-button-outline ui-button-sm">
          Form styles
        </RouterLink>
      </div>

      <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
      <Notice v-if="errorText" class="mt-4" kind="error" :message="errorText" />
      <Notice v-if="statusText" class="mt-4" kind="status" :message="statusText" />

      <p v-if="lock.blocked.value" class="mt-4 rounded-md border border-destructive px-3 py-2 text-sm" data-testid="invoice-settings-locked">
        {{ lock.message.value || t('invoiceSettingsLocked') }}
        <button type="button" class="ml-2 underline" data-testid="invoice-settings-takeover" @click="takeOver">
          {{ t('companySettingsTakeOver') }}
        </button>
      </p>

      <form v-if="settings" class="mt-6 space-y-8" data-testid="invoice-settings-form" @submit.prevent="save">
        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsHeader') }}</legend>
          <p class="text-sm text-muted-foreground">{{ t('invoiceSettingsHeaderHint') }}</p>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showLogo" data-testid="invoice-show-logo" type="checkbox" /> {{ t('invoiceSettingsShowLogo') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showCompanyName" data-testid="invoice-show-company-name" type="checkbox" /> {{ t('invoiceSettingsShowCompanyName') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showLegalName" data-testid="invoice-show-legal-name" type="checkbox" /> {{ t('invoiceSettingsShowLegalName') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showCompanyAddress" data-testid="invoice-show-company-address" type="checkbox" /> {{ t('invoiceSettingsShowAddress') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showCompanyPhone" data-testid="invoice-show-company-phone" type="checkbox" /> {{ t('invoiceSettingsShowPhone') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showCompanyEmail" data-testid="invoice-show-company-email" type="checkbox" /> {{ t('invoiceSettingsShowEmail') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showCompanyWebsite" data-testid="invoice-show-company-website" type="checkbox" /> {{ t('invoiceSettingsShowWebsite') }}</label>
        </fieldset>

        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsDefaults') }}</legend>
          <label class="block text-sm">
            {{ t('invoiceSettingsDefaultSalesAccount') }}
            <select v-model="form.defaultSalesAccountId" data-testid="invoice-default-sales-account" class="ui-field mt-1 block">
              <option :value="null">{{ t('invoiceSettingsNone') }}</option>
              <option v-for="account in settings.sales_accounts" :key="account.id" :value="account.id">
                {{ account.code }} — {{ account.name }}
              </option>
            </select>
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsDefaultSalesAccountHint') }}</span>
            <span v-if="errorFor('default_sales_account_id')" class="mt-1 block text-sm text-destructive">{{ errorFor('default_sales_account_id') }}</span>
          </label>
        </fieldset>

        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsLineColumns') }}</legend>
          <p class="text-sm text-muted-foreground">{{ t('invoiceSettingsLineColumnsHint') }}</p>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showItemColumn" data-testid="invoice-show-item-column" type="checkbox" /> {{ t('invoiceSettingsShowItemColumn') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showQtyColumn" data-testid="invoice-show-qty-column" type="checkbox" /> {{ t('invoiceSettingsShowQtyColumn') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showTaxColumn" data-testid="invoice-show-tax-column" type="checkbox" /> {{ t('invoiceSettingsShowTaxColumn') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showServiceDateColumn" data-testid="invoice-show-service-date-column" type="checkbox" /> {{ t('invoiceSettingsShowServiceDateColumn') }}</label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.hideZeroQtyLines" data-testid="invoice-hide-zero-qty-lines" type="checkbox" /> {{ t('invoiceSettingsHideZeroQtyLines') }}</label>
        </fieldset>

        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsTaxFooter') }}</legend>
          <label class="block text-sm">
            {{ t('invoiceSettingsTaxNumber') }}
            <input v-model="form.taxNumber" maxlength="50" data-testid="invoice-tax-number" class="ui-field mt-1 block" />
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsTaxNumberHint') }}</span>
            <span v-if="errorFor('tax_number')" class="mt-1 block text-sm text-destructive">{{ errorFor('tax_number') }}</span>
          </label>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.showTaxNumber" data-testid="invoice-show-tax-number" type="checkbox" /> {{ t('invoiceSettingsShowTaxNumber') }}</label>
          <label class="block text-sm">
            {{ t('invoiceSettingsFooterMessage') }}
            <textarea v-model="form.footerMessage" rows="3" data-testid="invoice-footer-message" class="ui-field mt-1 block"></textarea>
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsFooterHint') }}</span>
            <span v-if="errorFor('footer_message')" class="mt-1 block text-sm text-destructive">{{ errorFor('footer_message') }}</span>
          </label>
        </fieldset>

        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsEmailing') }}</legend>
          <p class="text-sm text-muted-foreground">{{ t('invoiceSettingsEmailingHint') }}</p>
          <label class="block text-sm">
            {{ t('invoiceSettingsSenderName') }}
            <input v-model="form.emailFromName" maxlength="255" data-testid="invoice-email-from-name" class="ui-field mt-1 block" />
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsSenderNameHint') }}</span>
            <span v-if="errorFor('email_from_name')" class="mt-1 block text-sm text-destructive">{{ errorFor('email_from_name') }}</span>
          </label>
          <label class="block text-sm">
            {{ t('invoiceSettingsReplyTo') }}
            <input v-model="form.emailFromAddress" type="email" maxlength="255" data-testid="invoice-email-from-address" class="ui-field mt-1 block" />
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsReplyToHint') }}</span>
            <span v-if="errorFor('email_from_address')" class="mt-1 block text-sm text-destructive">{{ errorFor('email_from_address') }}</span>
          </label>
          <label class="block text-sm">
            {{ t('invoiceSettingsDefaultMessage') }}
            <textarea v-model="form.emailDefaultMessage" rows="4" data-testid="invoice-email-default-message" class="ui-field mt-1 block"></textarea>
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsDefaultMessageHint') }}</span>
            <span v-if="errorFor('email_default_message')" class="mt-1 block text-sm text-destructive">{{ errorFor('email_default_message') }}</span>
          </label>
        </fieldset>

        <fieldset class="space-y-4 rounded-lg border border-border p-4">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsPaymentInstructions') }}</legend>
          <label class="block text-sm">
            {{ t('invoiceSettingsHowCustomersPay') }}
            <textarea v-model="form.paymentInstructions" rows="4" maxlength="2000" data-testid="invoice-payment-instructions" class="ui-field mt-1 block"></textarea>
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('invoiceSettingsPaymentInstructionsHint') }}</span>
            <span v-if="errorFor('payment_instructions')" class="mt-1 block text-sm text-destructive">{{ errorFor('payment_instructions') }}</span>
          </label>
        </fieldset>

        <fieldset class="space-y-3 rounded-lg border border-border p-4" data-testid="statement-columns">
          <legend class="px-1 text-sm font-medium">{{ t('invoiceSettingsStatementColumns') }}</legend>
          <p class="text-xs text-muted-foreground">{{ t('invoiceSettingsStatementColumnsHint') }}</p>
          <div class="grid gap-4 sm:grid-cols-2">
            <div>
              <p class="text-sm font-medium">{{ t('invoiceSettingsStatementOpen') }}</p>
              <label v-for="column in [
                { key: 'po', label: 'invoiceSettingsColumnPo' },
                { key: 'memo', label: 'invoiceSettingsColumnMemo' },
                { key: 'terms', label: 'invoiceSettingsColumnTerms' },
                { key: 'due_date', label: 'invoiceSettingsColumnDueDate' },
                { key: 'days_past_due', label: 'invoiceSettingsColumnDaysPastDue' },
                { key: 'original', label: 'invoiceSettingsColumnOriginal' },
                { key: 'paid', label: 'invoiceSettingsColumnPaid' },
              ]" :key="column.key" class="mt-2 flex items-center gap-2 text-sm">
                <input v-model="form.statementOpenKeys" type="checkbox" :value="column.key" :data-testid="`statement-open-${column.key}`" />
                {{ t(column.label) }}
              </label>
            </div>
            <div>
              <p class="text-sm font-medium">{{ t('invoiceSettingsStatementActivity') }}</p>
              <label v-for="column in [
                { key: 'type', label: 'invoiceSettingsColumnType' },
                { key: 'po', label: 'invoiceSettingsColumnPo' },
                { key: 'memo', label: 'invoiceSettingsColumnMemo' },
              ]" :key="column.key" class="mt-2 flex items-center gap-2 text-sm">
                <input v-model="form.statementActivityKeys" type="checkbox" :value="column.key" :data-testid="`statement-activity-${column.key}`" />
                {{ t(column.label) }}
              </label>
            </div>
          </div>
        </fieldset>

        <div class="flex items-center justify-end">
          <button type="submit" class="ui-button ui-button-primary" data-testid="invoice-settings-save" :disabled="busy || !canWrite">
            {{ busy ? t('companySettingsSaving') : t('companySettingsSave') }}
          </button>
        </div>
      </form>
      <p v-else-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('loading') }}</p>
    </div>
    </SettingsLayout>
  </AppShell>
</template>
