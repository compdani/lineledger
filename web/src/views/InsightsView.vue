<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  insightsApi,
  type InsightHistory,
  type InsightRow,
  type InsightsApi,
} from '@/insights/api'

const props = defineProps<{ api?: InsightsApi }>()
const api = props.api ?? insightsApi

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const me = computed(() => cachedMe('staff'))
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const history = ref<InsightHistory | null>(null)
const page = ref(1)
const loading = ref(true)
const error = ref('')
const savingPreference = ref(false)
const savingNarration = ref(false)

async function load(): Promise<void> {
  if (!slug.value) return
  loading.value = true
  error.value = ''
  try {
    history.value = await api.history(slug.value, page.value)
  } catch {
    error.value = t('insightsLoadFailed')
    history.value = null
  } finally {
    loading.value = false
  }
}

async function toggleNarration(): Promise<void> {
  if (!history.value || savingNarration.value) return
  const next = !history.value.ai_narration
  savingNarration.value = true
  try {
    const saved = await api.setAINarration(slug.value, next)
    history.value.ai_narration = saved.ai_narration
  } catch {
    error.value = t('insightsSaveFailed')
  } finally {
    savingNarration.value = false
  }
}

async function toggleDashboard(): Promise<void> {
  if (!history.value || savingPreference.value) return
  const next = !history.value.show_on_dashboard
  savingPreference.value = true
  try {
    const saved = await api.setShowOnDashboard(slug.value, next)
    history.value.show_on_dashboard = saved.show_on_dashboard
  } catch {
    error.value = t('insightsSaveFailed')
  } finally {
    savingPreference.value = false
  }
}

function showTodayAgain(): void {
  if (!history.value) return
  for (const key of history.value.dismiss_keys) {
    try {
      localStorage.removeItem(key)
    } catch {
      // Storage can be unavailable; the card still reappears on next load.
    }
  }
  void router.push(`/${slug.value}/dashboard`)
}

function monthLabel(date: string): string {
  const parsed = new Date(`${date}T00:00:00`)
  return Number.isNaN(parsed.getTime())
    ? date
    : parsed.toLocaleDateString('en-US', { year: 'numeric', month: 'long' })
}

function dayLabel(date: string): string {
  const parsed = new Date(`${date}T00:00:00`)
  return Number.isNaN(parsed.getTime())
    ? date
    : parsed.toLocaleDateString('en-US', { month: 'short', day: 'numeric' })
}

function ctaLabel(row: InsightRow): string {
  return row.cta?.label ?? ''
}

async function go(next: number): Promise<void> {
  page.value = Math.max(1, next)
  await load()
}

watch(
  () => route.params.company,
  () => {
    page.value = 1
    void load()
  },
)

onMounted(load)
</script>

<template>
  <AppShell>
    <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
    <div class="mt-1 flex flex-wrap items-start justify-between gap-4">
      <div>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('insightsTitle') }}</h1>
        <p class="mt-1 max-w-2xl text-sm text-muted-foreground">{{ t('insightsIntro') }}</p>
      </div>

      <div v-if="history" class="ui-card max-w-md space-y-2 p-3">
        <label class="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            data-testid="insights-dashboard-switch"
            :checked="history.show_on_dashboard"
            :disabled="savingPreference"
            @change="toggleDashboard"
          />
          <span>
            <span class="font-medium">{{ t('insightsShowOnDashboard') }}</span>
            <span class="mt-0.5 block text-muted-foreground">{{ t('insightsShowOnDashboardHelp') }}</span>
          </span>
        </label>
        <label v-if="history.ai_narration_available" class="flex items-start gap-2 border-t border-border pt-2 text-sm">
          <input
            type="checkbox"
            data-testid="insights-ai-switch"
            :checked="history.ai_narration"
            :disabled="savingNarration"
            @change="toggleNarration"
          />
          <span>
            <span class="font-medium">{{ t('insightsAiNarration') }}</span>
            <span class="mt-0.5 block text-muted-foreground">{{ t('insightsAiNarrationHelp') }}</span>
          </span>
        </label>
        <button
          v-if="history.show_on_dashboard"
          type="button"
          class="text-sm text-primary underline"
          data-testid="insights-show-again"
          @click="showTodayAgain"
        >
          {{ t('insightsShowAgain') }}
        </button>
      </div>
    </div>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <p v-if="loading" class="mt-6 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <template v-else-if="history">
      <section v-if="history.health.has_data" class="mt-8" data-testid="insights-health">
        <div class="mb-3 flex items-baseline justify-between">
          <h2 class="text-lg font-semibold">{{ t('insightsHealthTitle') }}</h2>
          <span class="text-xs text-muted-foreground">{{ t('insightsHealthPeriod') }}</span>
        </div>
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-8">
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsRevenue') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.period.revenue_cents.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsNetIncome') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.period.net_income_cents.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsCash') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.period.cash_cents.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsGrossMargin') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.ratios.gross_margin.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsNetMargin') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.ratios.net_margin.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsCurrentRatio') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.ratios.current_ratio.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsCashRunway') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.ratios.cash_runway_months.display }}</p>
          </div>
          <div class="rounded-md border border-border px-3 py-2.5">
            <p class="text-xs text-muted-foreground">{{ t('insightsDso') }}</p>
            <p class="mt-1 text-lg font-semibold tabular-nums">{{ history.health.ratios.dso_days.display }}</p>
          </div>
        </div>
      </section>

      <section class="mt-8" data-testid="insights-history">
        <p
          v-if="!history.insights.length"
          class="rounded-lg border border-border bg-card px-4 py-10 text-center text-sm text-muted-foreground"
          data-testid="insights-empty"
        >
          {{ t('insightsEmpty') }}
        </p>
        <div v-else class="space-y-2">
          <template v-for="(row, index) in history.insights" :key="row.id">
            <h2
              v-if="index === 0 || monthLabel(row.date) !== monthLabel(history.insights[index - 1].date)"
              class="pt-4 text-sm font-semibold first:pt-0"
            >
              {{ monthLabel(row.date) }}
            </h2>
            <article class="flex items-start gap-3 rounded-md border border-border px-3 py-2.5" data-testid="insights-row">
              <span class="w-14 shrink-0 pt-0.5 text-xs tabular-nums text-muted-foreground">{{ dayLabel(row.date) }}</span>
              <div class="flex-1">
                <div class="flex flex-wrap items-center gap-2">
                  <p class="font-medium">{{ row.headline }}</p>
                  <span v-if="row.category_label" class="rounded-full bg-muted px-2 py-0.5 text-xs">{{ row.category_label }}</span>
                  <span v-if="row.source === 'ai'" class="text-xs text-muted-foreground" data-testid="insights-ai-marker">
                    {{ t('insightsWrittenWithAi') }}
                  </span>
                </div>
                <p class="mt-0.5 text-sm text-muted-foreground">{{ row.body }}</p>
              </div>
              <RouterLink
                v-if="row.cta"
                :to="row.cta.route"
                class="shrink-0 self-center text-sm text-primary underline"
              >
                {{ ctaLabel(row) }}
              </RouterLink>
            </article>
          </template>
        </div>

        <div v-if="history.total > history.per_page" class="mt-4 flex items-center gap-3 text-sm">
          <button
            type="button"
            class="ui-button ui-button-outline ui-button-sm"
            :disabled="page <= 1"
            @click="go(page - 1)"
          >
            {{ t('previous') }}
          </button>
          <span class="text-muted-foreground">{{ t('insightsPageOf', { page, pages: Math.ceil(history.total / history.per_page) }) }}</span>
          <button
            type="button"
            class="ui-button ui-button-outline ui-button-sm"
            :disabled="!history.has_more"
            @click="go(page + 1)"
          >
            {{ t('next') }}
          </button>
        </div>
      </section>
    </template>
  </AppShell>
</template>
