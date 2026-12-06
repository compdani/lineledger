<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { cachedMe } from '@/auth/session'
import OnboardingLayout from '@/components/OnboardingLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import {
  companyApi,
  CompanyApiError,
  type AccountingBasis,
  type ChartAccount,
  type ChartMode,
  type CompanyApi,
  type CompanySetupOptions,
  type ImportMode,
  type StartMode,
} from '@/companies/api'

const props = defineProps<{
  api?: CompanyApi
}>()

const api = props.api ?? companyApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const me = computed(() => cachedMe('staff'))
const isWelcome = computed(() => route.name === 'welcome')

const options = ref<CompanySetupOptions | null>(null)
const loading = ref(true)
const busy = ref(false)
const chartLoading = ref(false)
const step = ref(1)
const loadError = ref('')
const errorText = ref('')
const fieldErrors = ref<Record<string, string[]>>({})
const preview = ref<ChartAccount[]>([])
const selected = reactive<Record<string, boolean>>({})

const form = reactive({
  name: '',
  region: '',
  currencyCode: 'USD',
  fiscalMonth: 1,
  timezone: '',
  basis: 'accrual' as AccountingBasis,
  startMode: 'fresh' as StartMode | 'restore-backup',
  importMode: 'opening_balance' as ImportMode,
  startDate: todayDateString(),
  organizationType: 'sole_proprietorship',
  contributionMethod: 'deferral',
  industry: 'general',
  chartMode: 'standard' as ChartMode,
  sourceCompanyId: '',
  chargesTax: true,
  taxNumber: '',
  features: {} as Record<string, boolean>,
})

const timezoneTouched = ref(false)

const STEPS = [
  { number: 1, label: 'companySetupStepOrganization' },
  { number: 2, label: 'companySetupStepType' },
  { number: 3, label: 'companySetupStepIndustry' },
  { number: 4, label: 'companySetupStepModules' },
  { number: 5, label: 'companySetupStepTax' },
  { number: 6, label: 'companySetupStepStart' },
  { number: 7, label: 'companySetupStepChart' },
  { number: 8, label: 'companySetupStepConfirm' },
] as const

function todayDateString(): string {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
}

function errorFor(field: string): string {
  return fieldErrors.value[field]?.[0] ?? ''
}

function currencyLabel(code: string): string {
  return options.value?.currencies.find((currency) => currency.code === code)?.label ?? code
}

function monthLabel(month: number): string {
  return options.value?.fiscal_year_start_months.find((item) => Number(item.value) === month)?.label ?? String(month)
}

const nonprofit = computed(() => ['club', 'non_profit'].includes(form.organizationType))
const visibleModules = computed(() =>
  (options.value?.modules ?? []).filter((module) => {
    if (module.key === 'features_employees') return options.value?.sections?.employees !== false
    if (module.key === 'features_inventory') return options.value?.sections?.inventory !== false
    if (module.key === 'features_fundraising') return options.value?.sections?.fundraising !== false
    return true
  }),
)
const organizationTypeLabel = computed(() => {
  const option = options.value?.organization_types.find((item) => item.value === form.organizationType)
  return option?.label ?? form.organizationType
})
const regionLabel = computed(() => {
  return options.value?.regions.find((region) => region.code === form.region)?.name ?? form.region
})
const industryLabel = computed(() => {
  return options.value?.industries.find((item) => item.value === form.industry)?.label ?? form.industry
})
const chartLabel = computed(() => {
  if (form.chartMode === 'minimal') return t('companySetupChartMinimal')
  if (form.chartMode === 'copy') {
    const source = options.value?.source_companies.find((company) => company.id === form.sourceCompanyId)
    return source ? t('companySetupChartCopied', { name: source.name }) : t('companySetupChartCopy')
  }
  return industryLabel.value
})
const selectedCount = computed(() => Object.values(selected).filter(Boolean).length)
const groupedPreview = computed(() => {
  const order = ['asset', 'liability', 'equity', 'income', 'expense']
  const groups: Record<string, ChartAccount[]> = {}
  for (const row of preview.value) {
    if (!selected[row.code] && !row.locked) continue
    groups[row.type] = groups[row.type] ?? []
    groups[row.type]!.push(row)
  }
  return order.filter((type) => groups[type]?.length).map((type) => ({ type, rows: groups[type] ?? [] }))
})
const reviewLines = computed(() => [
  { label: t('companySetupReviewName'), value: form.name.trim() },
  { label: t('companySetupReviewState'), value: regionLabel.value },
  { label: t('companySetupReviewOrganizationType'), value: organizationTypeLabel.value },
  ...(nonprofit.value
    ? [{ label: t('companySetupReviewContributionMethod'), value: form.contributionMethod === 'restricted_fund' ? t('companySetupContributionRestrictedFund') : t('companySetupContributionDeferral') }]
    : []),
  { label: t('companySetupReviewCurrency'), value: currencyLabel(form.currencyCode) },
  { label: t('companySetupReviewFiscal'), value: monthLabel(form.fiscalMonth) },
  { label: t('companySetupReviewTimezone'), value: form.timezone },
  { label: t('companySetupReviewBasis'), value: form.basis === 'cash' ? t('companySetupBasisCash') : t('companySetupBasisAccrual') },
  { label: t('companySetupReviewIndustry'), value: industryLabel.value },
  { label: t('companySetupReviewChart'), value: chartLabel.value },
  {
    label: t('companySetupReviewStart'),
    value:
      form.startMode === 'fresh'
        ? t('companySetupReviewFresh', { date: form.startDate })
        : form.importMode === 'full_history'
          ? t('companySetupReviewFullHistory')
          : t('companySetupReviewOpeningBalances'),
  },
])

function applyIndustryDefaults(): void {
  const industry = options.value?.industries.find((item) => item.value === form.industry)
  if (!industry || !options.value) return
  for (const module of options.value.modules) {
    const short = module.key.replace(/^features_/, '')
    form.features[module.key] = industry.recommended_features[short] ?? false
  }
}

watch(
  () => form.region,
  (region) => {
    if (timezoneTouched.value || !options.value) return
    form.timezone = options.value.region_timezones[region] ?? options.value.defaults.timezone
  },
)

watch(
  () => form.industry,
  () => applyIndustryDefaults(),
)

watch(
  () => form.chartMode,
  (mode) => {
    if (mode !== 'copy') form.sourceCompanyId = ''
  },
)

async function loadOptions(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    options.value = await api.setupOptions()
    form.currencyCode = options.value.defaults.currency_code
    form.fiscalMonth = options.value.defaults.fiscal_year_start_month
    form.basis = options.value.defaults.accounting_basis
    form.timezone = options.value.defaults.timezone
    form.organizationType = options.value.defaults.organization_type
    form.contributionMethod = options.value.defaults.contribution_method
    form.industry = options.value.defaults.industry
    form.chartMode = options.value.defaults.chart_mode
    form.chargesTax = options.value.defaults.charges_tax
    form.features = Object.fromEntries(
      (options.value.modules ?? []).map((module) => [module.key, options.value?.defaults.features?.[module.key] ?? module.default]),
    )
    applyIndustryDefaults()
  } catch {
    loadError.value = t('companySetupLoadFailed')
  } finally {
    loading.value = false
  }
}

function validateStepOne(): boolean {
  fieldErrors.value = {}
  errorText.value = ''
  if (!form.name.trim()) {
    fieldErrors.value.name = [t('companySetupNameRequired')]
    return false
  }
  if (!form.region) {
    fieldErrors.value.region = [t('companySetupRegionRequired')]
    return false
  }
  return true
}

function validateStepThree(): boolean {
  fieldErrors.value = {}
  if (form.chartMode === 'copy' && !form.sourceCompanyId) {
    fieldErrors.value.source_company_id = [t('companySetupSourceRequired')]
    return false
  }
  return true
}

function validateStepFive(): boolean {
  fieldErrors.value = {}
  if (form.taxNumber.trim().length > 50) {
    fieldErrors.value.tax_number = [t('companySetupTaxNumberTooLong')]
    return false
  }
  return true
}

function onOrganizationTypeChange(): void {
  if (!nonprofit.value) form.contributionMethod = 'deferral'
}

async function loadChartPreview(): Promise<void> {
  chartLoading.value = true
  fieldErrors.value = {}
  try {
    preview.value = await api.chartPreview({
      industry: form.industry,
      chart_mode: form.chartMode,
      organization_type: form.organizationType,
      ...(form.chartMode === 'copy' ? { source_company_id: form.sourceCompanyId } : {}),
      charges_tax: form.chargesTax,
      features: featureGates(),
    })
    const next: Record<string, boolean> = {}
    for (const row of preview.value) {
      next[row.code] = row.locked || row.default_selected
      if (row.code in selected && !row.locked) next[row.code] = selected[row.code] ?? true
    }
    for (const key of Object.keys(selected)) delete selected[key]
    Object.assign(selected, next)
  } catch (err) {
    if (err instanceof CompanyApiError && err.status === 422) {
      fieldErrors.value = err.fields
      errorText.value = Object.values(err.fields)[0]?.[0] ?? t('companySetupInvalid')
      step.value = 3
    } else {
      errorText.value = t('companySetupChartFailed')
    }
  } finally {
    chartLoading.value = false
  }
}

function featureGates(): Record<string, boolean> {
  return {
    inventory: form.features.features_inventory ?? false,
    employees: form.features.features_employees ?? false,
    fixed_assets: form.features.features_fixed_assets ?? false,
    estimates: form.features.features_estimates ?? false,
    sales_orders: form.features.features_sales_orders ?? false,
    recurring_invoices: form.features.features_recurring_invoices ?? false,
    recurring_bills: form.features.features_recurring_bills ?? false,
    classes: form.features.features_classes ?? false,
    locations: form.features.features_locations ?? false,
    budgets: form.features.features_budgets ?? false,
    membership: form.features.features_membership ?? false,
    fundraising: form.features.features_fundraising ?? false,
  }
}

async function next(): Promise<void> {
  errorText.value = ''
  if (step.value === 1) {
    if (!validateStepOne()) return
  } else if (step.value === 2) {
    if (!nonprofit.value) form.contributionMethod = 'deferral'
  } else if (step.value === 3) {
    if (!validateStepThree()) return
  } else if (step.value === 5) {
    if (!validateStepFive()) return
  } else if (step.value === 6) {
    if (form.startMode === 'restore-backup') {
      await router.push('/companies/restore')
      return
    }
    if (form.startMode === 'import') {
      await submit()
      return
    }
  }
  if (step.value < 8) step.value += 1
  if (step.value === 7) await loadChartPreview()
}

function back(): void {
  errorText.value = ''
  if (step.value > 1) step.value -= 1
}

function jumpTo(target: number): void {
  // Laravel only allows jumping back to an already-completed step; forward
  // movement must go through next() so each step is validated.
  if (target >= 1 && target < step.value) {
    errorText.value = ''
    step.value = target
  }
}

function payload() {
  return {
    name: form.name.trim(),
    region: form.region,
    currency_code: form.currencyCode,
    fiscal_year_start_month: form.fiscalMonth,
    timezone: form.timezone,
    accounting_basis: form.basis,
    start_mode: form.startMode === 'import' ? 'import' as const : 'fresh' as const,
    ...(form.startMode === 'fresh'
      ? { start_date: form.startDate }
      : { import_mode: form.importMode }),
    organization_type: form.organizationType,
    ...(nonprofit.value ? { contribution_method: form.contributionMethod } : {}),
    industry: form.industry,
    chart_mode: form.chartMode,
    ...(form.chartMode === 'copy' ? { source_company_id: form.sourceCompanyId } : {}),
    charges_tax: form.chargesTax,
    ...(form.taxNumber.trim() ? { tax_number: form.taxNumber.trim() } : {}),
    ...(form.startMode === 'fresh' ? { selected_accounts: Object.entries(selected).filter(([, on]) => on).map(([code]) => code) } : {}),
    ...form.features,
  }
}

async function submit(): Promise<void> {
  if (!validateStepOne()) {
    step.value = 1
    return
  }
  if (step.value >= 3 && !validateStepThree()) {
    step.value = 3
    return
  }
  busy.value = true
  errorText.value = ''
  fieldErrors.value = {}
  try {
    const created = await api.createCompany(payload())
    await router.push(created.next)
  } catch (err) {
    if (err instanceof CompanyApiError && err.status === 422) {
      fieldErrors.value = err.fields
      errorText.value = t('companySetupInvalid')
      if (err.fields.name || err.fields.region || err.fields.currency_code || err.fields.fiscal_year_start_month || err.fields.timezone || err.fields.accounting_basis) {
        step.value = 1
      } else if (err.fields.organization_type || err.fields.contribution_method) {
        step.value = 2
      } else if (err.fields.industry || err.fields.chart_mode || err.fields.source_company_id) {
        step.value = 3
      } else if (err.fields.tax_number) {
        step.value = 5
      } else if (err.fields.start_date || err.fields.import_mode || err.fields.start_mode) {
        step.value = 6
      }
    } else if (err instanceof CompanyApiError && err.status === 409) {
      errorText.value = t('companySetupSlugConflict')
    } else {
      errorText.value = t('companySetupFailed')
    }
  } finally {
    busy.value = false
  }
}

onMounted(async () => {
  if (isWelcome.value && me.value && me.value.companies.length > 0) {
    await router.replace({ name: 'companies' })
    return
  }
  await loadOptions()
})
</script>

<template>
  <OnboardingLayout>
    <div>
      <h1 class="text-2xl font-semibold">Set up your organization</h1>
      <p class="mt-2 text-sm text-muted-foreground">A few quick questions tailor your chart of accounts, tax codes, and terminology. You can change everything later.</p>

      <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
      <Notice v-if="errorText" class="mt-4" kind="error" :message="errorText" />

      <div v-if="options" class="mt-6 grid items-start gap-6 md:grid-cols-[16rem_minmax(0,1fr)]">
      <ol class="ui-card grid gap-1 bg-card p-3" aria-label="Setup progress" data-testid="setup-steps">
        <li v-for="item in STEPS" :key="item.number">
          <button
            type="button"
            class="flex w-full items-center gap-3 rounded-md px-3 py-2 text-left text-sm"
            :class="[
              step === item.number ? 'bg-muted font-semibold' : 'enabled:hover:bg-muted',
              item.number > step ? 'opacity-60' : '',
            ]"
            :disabled="item.number >= step"
            :aria-current="step === item.number ? 'step' : undefined"
            :data-testid="`setup-step-${item.number}`"
            @click="jumpTo(item.number)"
          >
            <span class="inline-flex size-6 shrink-0 items-center justify-center rounded-full border text-xs"
              :class="step > item.number ? 'border-positive bg-positive text-white' : step === item.number ? 'border-foreground' : 'border-border'">
              {{ step > item.number ? '✓' : item.number }}
            </span>
            {{ t(item.label) }}
          </button>
        </li>
      </ol>

      <form class="ui-card min-w-0 space-y-5 bg-card p-4 sm:p-6" @submit.prevent="submit">
        <section v-if="step === 1" class="space-y-4" data-testid="setup-step-one">
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupName') }}</span>
            <input v-model="form.name" data-testid="company-name" class="ui-field" type="text" maxlength="255" autocomplete="organization" />
            <span v-if="errorFor('name')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('name') }}</span>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupState') }}</span>
            <select v-model="form.region" data-testid="company-region" class="ui-field">
              <option value="">{{ t('companySetupSelectState') }}</option>
              <option v-for="region in options.regions" :key="region.code" :value="region.code">{{ region.name }}</option>
            </select>
            <span v-if="errorFor('region')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('region') }}</span>
          </label>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('companySetupCurrency') }}</span>
              <select v-model="form.currencyCode" data-testid="company-currency" class="ui-field">
                <option v-for="currency in options.currencies" :key="currency.code" :value="currency.code">{{ currency.label }}</option>
              </select>
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('companySetupFiscalMonth') }}</span>
              <select v-model.number="form.fiscalMonth" data-testid="company-fiscal-month" class="ui-field">
                <option v-for="month in options.fiscal_year_start_months" :key="month.value" :value="Number(month.value)">{{ month.label }}</option>
              </select>
            </label>
          </div>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupTimezone') }}</span>
            <select v-model="form.timezone" data-testid="company-timezone" class="ui-field" @change="timezoneTouched = true">
              <option v-for="zone in options.timezones" :key="zone.value" :value="zone.value">{{ zone.label }}</option>
              <option v-if="!options.timezones.some((zone) => zone.value === form.timezone)" :value="form.timezone">{{ form.timezone }}</option>
            </select>
            <span v-if="errorFor('timezone')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('timezone') }}</span>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupBasis') }}</span>
            <select v-model="form.basis" data-testid="company-basis" class="ui-field">
              <option v-for="basis in options.accounting_bases" :key="basis.value" :value="basis.value">{{ basis.label }}</option>
            </select>
          </label>
        </section>

        <section v-if="step === 2" class="space-y-5" data-testid="setup-step-two">
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupOrganizationType') }}</span>
            <select v-model="form.organizationType" data-testid="wizard-organization-type" class="ui-field" @change="onOrganizationTypeChange">
              <option v-for="option in options.organization_types" :key="option.value" :value="option.value">{{ option.label }} — {{ option.description }}</option>
            </select>
            <span class="mt-1 block text-xs font-normal text-muted-foreground">{{ t('companySetupOrganizationTypeHint') }}</span>
          </label>
          <label v-if="nonprofit" class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupContributionMethod') }}</span>
            <select v-model="form.contributionMethod" data-testid="wizard-contribution-method" class="ui-field">
              <option value="deferral">{{ t('companySetupContributionDeferral') }}</option>
              <option value="restricted_fund">{{ t('companySetupContributionRestrictedFund') }}</option>
            </select>
          </label>
        </section>

        <section v-if="step === 3" class="space-y-5" data-testid="setup-step-three">
          <h2 class="text-lg font-medium">{{ t('companySetupIndustryTitle') }}</h2>
          <fieldset class="space-y-2" data-testid="wizard-chart-mode">
            <legend class="sr-only">{{ t('companySetupChartMode') }}</legend>
            <label v-for="mode in options.chart_modes" :key="mode.value" class="flex items-start gap-2 text-sm">
              <input v-model="form.chartMode" type="radio" name="chart-mode" :value="mode.value" class="mt-1" :data-testid="'chart-mode-' + mode.value" />
              <span>
                <span class="font-medium">{{ mode.label }}</span>
                <span class="block text-muted-foreground">{{ mode.help }}</span>
              </span>
            </label>
          </fieldset>

          <fieldset v-if="form.chartMode === 'standard'" class="space-y-2" data-testid="wizard-industry">
            <legend class="text-sm font-medium">{{ t('companySetupIndustry') }}</legend>
            <label v-for="industry in options.industries" :key="industry.value" class="flex items-start gap-2 text-sm">
              <input v-model="form.industry" type="radio" name="industry" :value="industry.value" class="mt-1" :data-testid="'industry-' + industry.value" />
              <span>
                <span class="font-medium">{{ industry.label }}</span>
                <span class="block text-muted-foreground">{{ industry.description }}</span>
              </span>
            </label>
          </fieldset>

          <div v-else-if="form.chartMode === 'copy'" class="space-y-3">
            <p v-if="options.source_companies.length === 0" class="text-sm text-muted-foreground" data-testid="wizard-no-sources">
              {{ t('companySetupNoSourceCompanies') }}
            </p>
            <label v-else class="grid gap-1 text-sm font-medium">
              <span>{{ t('companySetupCopyFrom') }}</span>
              <select v-model="form.sourceCompanyId" data-testid="wizard-source-company" class="ui-field">
                <option value="">{{ t('companySetupChooseCompany') }}</option>
                <option v-for="company in options.source_companies" :key="company.id" :value="company.id">{{ company.name }}</option>
              </select>
              <span v-if="errorFor('source_company_id')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('source_company_id') }}</span>
              <span class="mt-1 block text-xs font-normal text-muted-foreground">{{ t('companySetupCopyHint') }}</span>
            </label>
          </div>

          <p v-else class="text-sm text-muted-foreground" data-testid="wizard-minimal-hint">{{ t('companySetupMinimalHint') }}</p>
        </section>

        <section v-if="step === 4" class="space-y-5" data-testid="setup-step-four">
          <h2 class="text-lg font-medium">{{ t('companySetupModulesTitle') }}</h2>
          <p class="text-sm text-muted-foreground">{{ t('companySetupModulesIntro') }}</p>
          <fieldset class="space-y-3" data-testid="wizard-features">
            <label v-for="module in visibleModules" :key="module.key" class="flex items-start gap-2 text-sm">
              <input v-model="form.features[module.key]" :data-testid="'wizard-' + module.key.replaceAll('_', '-')" type="checkbox" class="mt-1" />
              <span>
                <span class="font-medium">{{ module.label }}</span>
                <span class="block text-muted-foreground">{{ module.description }}</span>
              </span>
            </label>
          </fieldset>
        </section>

        <section v-if="step === 5" class="space-y-4" data-testid="setup-step-five">
          <h2 class="text-lg font-medium">{{ t('companySetupTaxTitle') }}</h2>
          <label class="flex items-start gap-2 text-sm">
            <input v-model="form.chargesTax" type="checkbox" data-testid="wizard-charges-tax" class="mt-1" />
            <span>
              <span class="font-medium">{{ t('companySetupChargesTax') }}</span>
              <span class="block text-muted-foreground">{{ t('companySetupChargesTaxHint') }}</span>
            </span>
          </label>
          <label v-if="form.chargesTax" class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupTaxNumber') }}</span>
            <input v-model="form.taxNumber" data-testid="wizard-tax-number" maxlength="50" class="ui-field" />
            <span class="mt-1 block text-xs font-normal text-muted-foreground">{{ t('companySetupTaxNumberHint') }}</span>
            <span v-if="errorFor('tax_number')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('tax_number') }}</span>
          </label>
        </section>

        <section v-if="step === 6" class="space-y-4" data-testid="setup-step-six">
          <h2 class="text-lg font-medium">{{ t('companySetupHowToStart') }}</h2>
          <fieldset class="space-y-3">
            <label class="flex items-start gap-2 text-sm">
              <input v-model="form.startMode" data-testid="start-mode-fresh" type="radio" value="fresh" class="mt-1" />
              <span>
                <span class="font-medium">{{ t('companySetupStartFresh') }}</span>
                <span class="block text-muted-foreground">{{ t('companySetupStartFreshHint') }}</span>
              </span>
            </label>
            <label class="flex items-start gap-2 text-sm">
              <input v-model="form.startMode" data-testid="start-mode-import" type="radio" value="import" class="mt-1" />
              <span>
                <span class="font-medium">{{ t('companySetupStartImport') }}</span>
                <span class="block text-muted-foreground">{{ t('companySetupStartImportHint') }}</span>
              </span>
            </label>
            <label class="flex items-start gap-2 text-sm">
              <input v-model="form.startMode" data-testid="start-mode-restore" type="radio" value="restore-backup" class="mt-1" />
              <span>
                <span class="font-medium">{{ t('companiesRestoreTitle') }}</span>
                <span class="block text-muted-foreground">{{ t('companySetupStartRestoreHint') }}</span>
              </span>
            </label>
          </fieldset>
          <label v-if="form.startMode === 'fresh'" class="grid gap-1 text-sm font-medium">
            <span>{{ t('companySetupStartDate') }}</span>
            <input v-model="form.startDate" data-testid="start-date" class="ui-field w-auto max-w-xs" type="date" />
            <span v-if="errorFor('start_date')" class="mt-1 block text-sm font-normal text-destructive">{{ errorFor('start_date') }}</span>
            <span class="mt-1 block text-xs font-normal text-muted-foreground">{{ t('companySetupStartDateHint') }}</span>
          </label>
          <fieldset v-else-if="form.startMode === 'import'" class="space-y-3">
            <legend class="text-sm font-medium">{{ t('companySetupImportWhat') }}</legend>
            <label class="flex items-start gap-2 text-sm">
              <input v-model="form.importMode" data-testid="import-mode-opening" type="radio" value="opening_balance" class="mt-1" />
              <span>
                <span class="font-medium">{{ t('companySetupImportOpening') }}</span>
                <span class="block text-muted-foreground">{{ t('companySetupImportOpeningHint') }}</span>
              </span>
            </label>
            <label class="flex items-start gap-2 text-sm">
              <input v-model="form.importMode" data-testid="import-mode-history" type="radio" value="full_history" class="mt-1" />
              <span>
                <span class="font-medium">{{ t('companySetupImportHistory') }}</span>
                <span class="block text-muted-foreground">{{ t('companySetupImportHistoryHint') }}</span>
              </span>
            </label>
          </fieldset>
        </section>

        <section v-if="step === 7" class="space-y-4" data-testid="setup-step-seven">
          <h2 class="text-lg font-medium">{{ t('companySetupReviewAccounts') }}</h2>
          <p class="text-sm text-muted-foreground">{{ t('companySetupReviewAccountsHint') }}</p>
          <p v-if="chartLoading" class="text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
          <div v-else class="space-y-4" data-testid="wizard-chart-preview">
            <div v-for="group in groupedPreview" :key="group.type">
              <h3 class="mb-2 text-sm font-medium">{{ t('accountType' + group.type.charAt(0).toUpperCase() + group.type.slice(1)) }}</h3>
              <div class="divide-y divide-border rounded-lg border border-border">
                <label v-for="row in group.rows" :key="row.code" class="flex items-center justify-between gap-3 px-4 py-2 text-sm">
                  <span class="flex items-center gap-2">
                    <input v-model="selected[row.code]" type="checkbox" :disabled="row.locked" :data-testid="'chart-account-' + row.code" />
                    <span class="font-mono">{{ row.code }}</span>
                    <span>{{ row.name }}</span>
                  </span>
                  <UiBadge v-if="row.is_system" tone="neutral">{{ t('companySetupSystemAccount') }}</UiBadge>
                </label>
              </div>
            </div>
          </div>
        </section>

        <section v-if="step === 8" class="space-y-3" data-testid="setup-step-eight">
          <h2 class="text-lg font-medium">{{ t('companySetupReviewTitle') }}</h2>
          <dl class="divide-y divide-border rounded-lg border border-border bg-card">
            <div v-for="line in reviewLines" :key="line.label" class="flex items-start justify-between gap-4 px-4 py-2.5 text-sm">
              <dt class="text-muted-foreground">{{ line.label }}</dt>
              <dd class="text-right font-medium">{{ line.value }}</dd>
            </div>
            <div class="flex items-start justify-between gap-4 px-4 py-2.5 text-sm">
              <dt class="text-muted-foreground">{{ t('companySetupReviewAccounts') }}</dt>
              <dd class="text-right font-medium">{{ selectedCount }}</dd>
            </div>
          </dl>
          <p class="text-sm text-muted-foreground">{{ t('companySetupReviewHint') }}</p>
        </section>

        <div class="flex flex-wrap items-center justify-between gap-3 pt-2">
          <button type="button" class="ui-button ui-button-outline" :disabled="busy || step === 1" data-testid="setup-back" @click="back">
            {{ t('companySetupBack') }}
          </button>
          <button
            v-if="step < 8"
            type="button"
            class="ui-button ui-button-primary"
            data-testid="setup-next"
            :disabled="loading || chartLoading"
            @click="next"
          >
            {{ step === 6 && form.startMode === 'restore-backup' ? t('companiesRestoreTitle') : step === 6 && form.startMode === 'import' ? t('companySetupBeginImport') : t('companySetupContinue') }}
          </button>
          <button
            v-else
            type="submit"
            class="ui-button ui-button-primary"
            data-testid="setup-create"
            :disabled="busy"
          >
            {{ busy ? t('companySetupCreating') : t('companySetupCreate') }}
          </button>
        </div>
      </form>
      </div>
    </div>
  </OnboardingLayout>
</template>
