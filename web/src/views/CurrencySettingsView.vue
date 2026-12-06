<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { todayDateString } from '@/accounting/api'
import {
  currencySettingsApi,
  CurrencySettingsApiError,
  type CompanyCurrencySettings,
  type CurrencySettingsApi,
} from '@/currencies/api'

const props = defineProps<{
  api?: CurrencySettingsApi
}>()

const api = props.api ?? currencySettingsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const settings = ref<CompanyCurrencySettings | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const currencyToEnable = ref('')
const rateCurrency = ref('')
const rateText = ref('')
const rateDate = ref(todayDateString())
const revalDate = ref(endOfMonthDate())
const deactivating = ref('')
const revaluating = ref(false)

function endOfMonthDate(): string {
  const now = new Date()
  const end = new Date(now.getFullYear(), now.getMonth() + 1, 0)
  const month = `${end.getMonth() + 1}`.padStart(2, '0')
  const day = `${end.getDate()}`.padStart(2, '0')
  return `${end.getFullYear()}-${month}-${day}`
}

const foreignCurrencies = computed(() => settings.value?.currencies ?? [])
const available = computed(() => settings.value?.available ?? [])

function sourceLabel(source: string): string {
  switch (source) {
    case 'manual':
      return t('currenciesSourceManual')
    case 'api':
      return t('currenciesSourceApi')
    case 'opening':
      return t('currenciesSourceOpening')
    default:
      return source
  }
}

function positiveDecimal(value: string): boolean {
  const rate = value.trim()
  return /^(?:[1-9]\d{0,9}(?:\.\d{1,8})?|0\.(?:[1-9]\d{0,7}|0[1-9]\d{0,6}|00[1-9]\d{0,5}|000[1-9]\d{0,4}|0000[1-9]\d{0,3}|00000[1-9]\d{0,2}|000000[1-9]\d?|0000000[1-9]))$/.test(rate)
}

function validDate(value: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(value) && !Number.isNaN(Date.parse(`${value}T00:00:00`))
}

async function load(): Promise<void> {
  if (!slug.value) {
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    settings.value = await api.getSettings(slug.value)
    if (!foreignCurrencies.value.some((row) => row.currency_code === rateCurrency.value)) {
      rateCurrency.value = foreignCurrencies.value[0]?.currency_code ?? ''
    }
  } catch (err) {
    settings.value = null
    loadError.value = err instanceof CurrencySettingsApiError ? t('currenciesLoadFailed') : t('unexpected')
  } finally {
    loading.value = false
  }
}

async function enableCurrency(): Promise<void> {
  if (!currencyToEnable.value) {
    errorText.value = t('currenciesRequiredCurrency')
    return
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    const code = currencyToEnable.value
    await api.enableCurrency(slug.value, code)
    currencyToEnable.value = ''
    statusText.value = t('currenciesEnabled', { code })
    await load()
  } catch {
    errorText.value = t('currenciesSaveFailed')
  } finally {
    busy.value = false
  }
}

async function saveRate(): Promise<void> {  errorText.value = ''
  statusText.value = ''
  if (!rateCurrency.value) {
    errorText.value = t('currenciesRequiredCurrency')
    return
  }
  if (!positiveDecimal(rateText.value)) {
    errorText.value = t('currenciesRequiredRate')
    return
  }
  if (!validDate(rateDate.value)) {
    errorText.value = t('currenciesRequiredDate')
    return
  }
  busy.value = true
  try {
    await api.saveManualRate(slug.value, {
      currency_code: rateCurrency.value,
      rate: rateText.value.trim(),
      rate_date: rateDate.value,
    })
    rateText.value = ''
    statusText.value = t('currenciesRateSaved')
    await load()
  } catch {
    errorText.value = t('currenciesSaveFailed')
  } finally {
    busy.value = false
  }
}

async function deactivate(rowID: string, code: string): Promise<void> {
  if (!rowID) return
  deactivating.value = rowID
  errorText.value = ''
  statusText.value = ''
  try {
    await api.deactivateCurrency(slug.value, rowID)
    statusText.value = t('currenciesDeactivated', { code })
    await load()
  } catch {
    errorText.value = t('currenciesSaveFailed')
  } finally {
    deactivating.value = ''
  }
}

async function runRevaluation(): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (!validDate(revalDate.value)) {
    errorText.value = t('currenciesRequiredDate')
    return
  }
  revaluating.value = true
  try {
    const result = await api.runRevaluation(slug.value, revalDate.value)
    statusText.value = result
      ? t('currenciesRevaluationPosted', { date: revalDate.value })
      : t('currenciesRevaluationUnchanged')
    await load()
  } catch (err) {
    if (err instanceof CurrencySettingsApiError && err.status === 400) {
      errorText.value = t('currenciesRevaluationMissingRate')
    } else if (err instanceof CurrencySettingsApiError && err.message && !err.message.startsWith('Currency settings request failed')) {
      errorText.value = err.message
    } else {
      errorText.value = t('currenciesSaveFailed')
    }
  } finally {
    revaluating.value = false
  }
}

onMounted(() => {
  void load()
})

watch(slug, () => {
  void load()
})
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <p class="text-sm text-muted-foreground">
      <RouterLink :to="`/${slug}/dashboard`" class="text-primary underline-offset-2 hover:underline">{{ company?.name ?? t('dashboard') }}</RouterLink>
    </p>
    <h2 class="mt-2 text-base font-semibold">{{ t('currenciesHeading') }}</h2>
    <p class="mt-2 max-w-3xl text-sm text-muted-foreground">
      {{ t('currenciesIntro', { home: settings?.home_currency.code ?? '' }) }}
    </p>

    <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
    <p v-else-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('currenciesLoading') }}</p>

    <div v-else-if="settings" class="mt-8 max-w-3xl space-y-8">
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />

      <section>
        <h2 class="text-lg font-semibold">{{ t('currenciesHomeLabel') }}</h2>
        <p class="mt-1" data-testid="home-currency">{{ settings.home_currency.code }} — {{ settings.home_currency.name }}</p>
        <p class="mt-1 text-xs text-muted-foreground">{{ t('currenciesHomeFixed') }}</p>
      </section>

      <section class="border-t border-border pt-6">
        <h3 class="text-base font-semibold">{{ t('currenciesForeignHeading') }}</h3>
        <p v-if="foreignCurrencies.length === 0" class="mt-2 text-sm text-muted-foreground" data-testid="no-foreign-currencies">
          {{ t('currenciesNone') }}
        </p>
        <div v-else class="mt-3 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-left text-sm" data-testid="currency-table">
            <thead class="bg-muted">
              <tr>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColCurrency') }}</th>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColAR') }}</th>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColAP') }}</th>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColStatus') }}</th>
                <th class="px-4 py-2 font-medium"></th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="row in foreignCurrencies" :key="row.id">
                <td class="whitespace-nowrap px-4 py-2 font-medium">{{ row.currency_code }}</td>
                <td class="whitespace-nowrap px-4 py-2 font-mono tabular-nums" :data-testid="`ar-${row.currency_code}`">{{ row.ar_account?.code ?? '' }}</td>
                <td class="whitespace-nowrap px-4 py-2 font-mono tabular-nums" :data-testid="`ap-${row.currency_code}`">{{ row.ap_account?.code ?? '' }}</td>
                <td class="whitespace-nowrap px-4 py-2">
                  <UiBadge :tone="row.is_active ? 'positive' : 'neutral'">{{ row.is_active ? t('currenciesActive') : t('currenciesInactive') }}</UiBadge>
                </td>
                <td class="whitespace-nowrap px-4 py-2 text-right">
                  <button
                    v-if="row.is_active"
                    type="button"
                    class="ui-button ui-button-ghost ui-button-sm text-destructive"
                    :disabled="deactivating === row.id"
                    :data-testid="`deactivate-${row.currency_code}`"
                    @click="deactivate(row.id, row.currency_code)"
                  >
                    {{ t('currenciesDeactivate') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <form v-if="available.length > 0" class="mt-4 flex flex-wrap items-end gap-3" data-testid="enable-form" @submit.prevent="enableCurrency">
          <label class="grid gap-1 text-sm font-medium">
            {{ t('currenciesAdd') }}
            <select v-model="currencyToEnable" data-testid="enable-currency" class="ui-field">
              <option value="">{{ t('currenciesSelect') }}</option>
              <option v-for="option in available" :key="option.code" :value="option.code">{{ option.label }}</option>
            </select>
          </label>
          <button type="submit" class="ui-button ui-button-primary" data-testid="enable-currency-submit" :disabled="busy">
            {{ t('currenciesEnable') }}
          </button>
        </form>
      </section>

      <section v-if="foreignCurrencies.length > 0" class="border-t border-border pt-6">
        <h3 class="text-base font-semibold">{{ t('currenciesRatesHeading') }}</h3>
        <p class="mt-1 text-xs text-muted-foreground">{{ t('currenciesRatesHint', { home: settings.home_currency.code }) }}</p>
        <form class="mt-3 flex flex-wrap items-end gap-3" data-testid="rate-form" @submit.prevent="saveRate">
          <label class="grid gap-1 text-sm font-medium">
            {{ t('currenciesColCurrency') }}
            <select v-model="rateCurrency" data-testid="rate-currency" class="ui-field">
              <option v-for="row in foreignCurrencies" :key="row.id" :value="row.currency_code">{{ row.currency_code }}</option>
            </select>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            {{ t('currenciesRate') }}
            <input v-model="rateText" data-testid="rate-value" class="ui-field w-32 font-mono" type="text" inputmode="decimal" autocomplete="off" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            {{ t('currenciesDate') }}
            <input v-model="rateDate" data-testid="rate-date" class="ui-field" type="date" />
          </label>
          <button type="submit" class="ui-button ui-button-primary" data-testid="save-rate" :disabled="busy">
            {{ t('currenciesSaveRate') }}
          </button>
        </form>

        <div v-if="settings.rates.length > 0" class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-left text-sm" data-testid="rate-table">
            <thead class="bg-muted">
              <tr>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColDate') }}</th>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesColPair') }}</th>
                <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('currenciesColRate') }}</th>
                <th class="px-4 py-2 font-medium">{{ t('currenciesColSource') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="rate in settings.rates" :key="rate.id">
                <td class="whitespace-nowrap px-4 py-2 tabular-nums">{{ rate.rate_date }}</td>
                <td class="whitespace-nowrap px-4 py-2">{{ rate.base_code }} → {{ rate.quote_code }}</td>
                <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums" :data-testid="`rate-${rate.id}`">{{ rate.rate }}</td>
                <td class="px-4 py-2">{{ sourceLabel(rate.source) }}<span v-if="rate.shared"> · {{ t('currenciesShared') }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <section v-if="foreignCurrencies.length > 0" class="border-t border-border pt-6">
        <h3 class="text-base font-semibold">{{ t('currenciesRevaluationHeading') }}</h3>
        <p class="mt-1 max-w-2xl text-xs text-muted-foreground">{{ t('currenciesRevaluationHelp') }}</p>
        <form class="mt-3 flex flex-wrap items-end gap-3" data-testid="revaluation-form" @submit.prevent="runRevaluation">
          <label class="grid gap-1 text-sm font-medium">
            {{ t('currenciesRevaluationAsOf') }}
            <input v-model="revalDate" data-testid="revaluation-date" class="ui-field" type="date" />
          </label>
          <button type="submit" class="ui-button ui-button-primary" data-testid="run-revaluation" :disabled="revaluating">
            {{ t('currenciesRunRevaluation') }}
          </button>
        </form>

        <div v-if="settings.revaluations.length > 0" class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table w-full text-left text-sm" data-testid="revaluation-table">
            <thead class="bg-muted">
              <tr>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesRevaluationAsOf') }}</th>
                <th class="px-4 py-2 font-medium">{{ t('currenciesRevaluationRates') }}</th>
                <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('currenciesRevaluationEntry') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="revaluation in settings.revaluations" :key="revaluation.id">
                <td class="whitespace-nowrap px-4 py-2 tabular-nums">{{ revaluation.as_of_date }}</td>
                <td class="px-4 py-2">
                  <span v-for="(rate, code) in revaluation.rate_snapshot" :key="code" class="mr-2 inline-block rounded bg-muted px-1.5 py-0.5 font-mono text-xs tabular-nums">
                    {{ code }} {{ rate }}
                  </span>
                </td>
                <td class="whitespace-nowrap px-4 py-2 font-mono text-xs">{{ revaluation.journal_entry_no }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      <p class="text-xs text-muted-foreground" data-testid="currency-gaps">{{ t('currenciesGaps') }}</p>
    </div>
    </SettingsLayout>
  </AppShell>
</template>
