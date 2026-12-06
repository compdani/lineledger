<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import { docBySlug, docPages } from '@/docs/content'

const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.slug === 'string' ? route.params.slug : ''))
const page = computed(() => docBySlug.get(slug.value) ?? null)
const hasScreenshots = computed(() => page.value?.blocks.some((block) => block.type === 'figure'))
const order = [
  { label: '', slugs: ['getting-started', 'creating-a-company', 'dashboard', 'insights'] },
  { label: 'Banking', slugs: ['banking'] },
  { label: 'Fundraising', slugs: ['fundraising'] },
  { label: 'Sales', slugs: ['customers', 'members', 'estimates', 'sales-orders', 'recurring', 'sales-receipts', 'customer-portal'] },
  { label: 'Purchases', slugs: ['vendors', 'purchase-orders'] },
  { label: 'Inventory', slugs: ['inventory'] },
  { label: 'Employees', slugs: ['employees', 'employee-portal'] },
  { label: 'Payroll', slugs: ['payroll'] },
  { label: 'Accounting', slugs: ['accounting', 'opening-balances', 'fixed-assets', 'multi-currency'] },
  { label: 'Reports', slugs: ['reports', 'budgets', 'tax-returns'] },
  { label: 'Documents', slugs: ['documents', 'inbox'] },
  { label: 'Settings & administration', slugs: ['lists', 'settings', 'migration', 'api', 'self-hosting', 'site-administration'] },
  { label: 'About', slugs: ['credits'] },
]
const orderedSlugs = new Set(order.flatMap((group) => group.slugs))
const groups = [
  ...order.map(({ label, slugs }) => ({ label, entries: slugs.flatMap((key) => docBySlug.get(key) ?? []) })),
  { label: 'More documentation', entries: docPages.filter((entry) => !orderedSlugs.has(entry.slug)) },
].filter((group) => group.entries.length)

</script>

<template>
  <AppShell>
    <div class="ui-layout-grid">
      <nav class="border-b border-border pb-4 md:border-b-0" data-testid="docs-nav" :aria-label="t('docsTitle')">
        <div v-for="group in groups" :key="group.label" class="mb-3 grid gap-0.5">
          <p v-if="group.label" class="px-3 text-xs font-medium text-muted-foreground">{{ group.label }}</p>
          <RouterLink v-for="entry in group.entries" :key="entry.slug" :to="`/docs/${entry.slug}`" class="ui-sidebar-item">
            {{ entry.title }}
          </RouterLink>
        </div>
      </nav>

      <article v-if="page" data-testid="docs-page" class="max-w-3xl">
        <h1 class="text-2xl font-semibold">{{ page.heading || page.title }}</h1>
        <p v-if="page.subheading" class="mt-1 text-sm text-muted-foreground">{{ page.subheading }}</p>
        <p v-if="hasScreenshots" class="mt-2 text-xs text-muted-foreground">{{ t('docsScreenshotNote') }}</p>
        <div class="mt-6 space-y-4 border-t border-border pt-6 text-sm leading-6">
          <template v-for="(block, index) in page.blocks" :key="index">
            <h2 v-if="block.type === 'heading'" class="mt-8 text-xl font-semibold first:mt-0">
              {{ block.text }}
            </h2>
            <h3 v-else-if="block.type === 'subheading'" class="mt-6 text-lg font-medium">
              {{ block.text }}
            </h3>
            <p v-else-if="block.type === 'paragraph'">{{ block.text }}</p>
            <ul v-else-if="block.type === 'list' && !block.ordered" class="list-disc space-y-1 ps-6">
              <li v-for="(item, itemIndex) in block.items" :key="itemIndex">{{ item }}</li>
            </ul>
            <ol v-else-if="block.type === 'list'" class="list-decimal space-y-1 ps-6">
              <li v-for="(item, itemIndex) in block.items" :key="itemIndex">{{ item }}</li>
            </ol>
            <div
              v-else-if="block.type === 'table'"
              class="my-6 overflow-x-auto rounded-lg border border-border"
              data-testid="docs-table"
            >
              <table class="w-full text-left text-sm">
                <thead v-if="block.columns.length" class="border-b border-border bg-muted/40">
                  <tr>
                    <th v-for="(column, columnIndex) in block.columns" :key="columnIndex" class="px-3 py-2 font-medium">
                      {{ column }}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(row, rowIndex) in block.rows" :key="rowIndex" class="border-t border-border">
                    <td v-for="(cell, cellIndex) in row" :key="cellIndex" class="px-3 py-2">
                      {{ cell }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <figure v-else-if="block.type === 'figure'" class="my-6" data-testid="docs-figure">
              <img
                v-if="block.src"
                :src="block.src"
                :alt="block.alt"
                loading="lazy"
                class="w-full rounded-lg border border-border shadow-sm"
              />
              <figcaption v-if="block.caption" class="mt-2 text-center text-sm text-muted-foreground">
                {{ block.caption }}
              </figcaption>
            </figure>
            <aside
              v-else-if="block.type === 'callout'"
              class="my-6 rounded-lg border px-4 py-3"
              :class="block.kind === 'warning' ? 'border-warning/40 bg-warning-bg/50' : block.kind === 'tip' ? 'border-positive/40 bg-positive-bg/40' : 'border-border bg-muted/40'"
              :data-testid="`docs-callout-${block.kind}`"
            >
              <p class="font-medium">{{ block.heading }}</p>
              <p class="mt-1 text-muted-foreground">{{ block.text }}</p>
            </aside>
            <pre v-else-if="block.type === 'code'" class="my-6 overflow-x-auto rounded-lg bg-muted p-4 font-mono text-xs"><code>{{ block.text }}</code></pre>
          </template>
        </div>
      </article>

      <div v-else class="max-w-3xl" data-testid="docs-missing">
        <h1 class="text-2xl font-semibold">{{ t('docsMissingTitle') }}</h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('docsMissingBody') }}</p>
      </div>
    </div>
  </AppShell>
</template>
