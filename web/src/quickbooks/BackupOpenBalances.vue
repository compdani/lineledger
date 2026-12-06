<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksBackupOpenBalances, QuickBooksBackupOpenRow } from './api'

type Side = 'receivables' | 'payables'
const props = defineProps<{
  balances: QuickBooksBackupOpenBalances
  side?: Side
}>()
const { t } = useI18n()

const inspectionDetails = [
  'rejected_chains', 'unresolved_chains', 'nonposting_chains', 'opaque_split_records',
  'rejected_link_records', 'opaque_link_records', 'unclassified_pairs',
] as const
const sideDetails = [
  'ambiguous_account_groups', 'ambiguous_party_groups', 'inconsistent_balance_groups',
  'groups_with_unresolved_links',
] as const
const pageSize = 25
const pageByBucket = ref<Record<string, number>>({})
const visibleDetails = computed(() => inspectionDetails.filter((key) => props.balances[key] > 0))
const sides = computed(() => {
  const kinds: Side[] = props.side ? [props.side] : ['receivables', 'payables']
  return kinds.map((kind) => {
    const side = props.balances[kind]
    const buckets = side ? [
      { rows: side.documents, count: side.document_count, cents: side.open_cents, label: 'quickbooksBackupOpenDocuments' },
      { rows: side.unapplied, count: side.credit_count, cents: side.unapplied_cents, label: 'quickbooksBackupOpenCredits' },
    ] : []
    const details = sideDetails.flatMap((key) => side && side[key] > 0 ? [{ key, count: side[key] }] : [])
    return { kind, buckets, details }
  })
})
const summaryBits = computed(() => sides.value.flatMap((entry) => entry.buckets)
  .filter((bucket) => bucket.count > 0)
  .map((bucket) => t(bucket.label, { count: bucket.count, amount: amount(bucket.cents) }, bucket.count))
  .join(' · '))

const amount = formatCents

function bucketKey(kind: string, label: string): string {
  return `${kind}:${label}`
}

function bucketPage(key: string): number {
  return pageByBucket.value[key] ?? 1
}

function bucketPages(count: number): number {
  return Math.max(1, Math.ceil(count / pageSize))
}

function setBucketPage(key: string, page: number) {
  pageByBucket.value = { ...pageByBucket.value, [key]: page }
}

function visibleBucketRows(rows: QuickBooksBackupOpenRow[] | undefined, key: string): QuickBooksBackupOpenRow[] {
  const list = rows ?? []
  const page = Math.min(bucketPage(key), bucketPages(list.length))
  return list.slice((page - 1) * pageSize, page * pageSize)
}

function hasAccountNames(rows: QuickBooksBackupOpenRow[] | undefined): boolean {
  return (rows ?? []).some((row) => !!row.account_name)
}

function accountLabel(row: QuickBooksBackupOpenRow): string {
  return [row.account_number, row.account_name].filter(Boolean).join(' ')
}
</script>

<template>
  <details :open="!!side" class="min-w-0 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">
      {{ t(side ? 'quickbooksBackupOpenTitle_' + side : 'quickbooksBackupOpenTitle') }}
      <span v-if="summaryBits" class="font-normal text-muted-foreground"> · {{ summaryBits }}</span>
    </summary>
    <div class="mt-2 space-y-3">
      <p>{{ t('quickbooksBackupOpenNotice') }}</p>
      <p v-if="balances.limited">{{ t('quickbooksBackupOpenLimited') }}</p>
      <template v-else>
        <p v-if="balances.samples_omitted">{{ t('quickbooksBackupOpenOmitted') }}</p>
        <section v-for="entry in sides" :key="entry.kind" class="space-y-2">
          <h4 v-if="!side" class="font-medium">{{ t('quickbooksBackupOpenTitle_' + entry.kind) }}</h4>
          <template v-if="entry.buckets.length">
            <div v-for="bucket in entry.buckets" :key="bucket.label" class="space-y-1">
              <p class="font-medium">{{ t(bucket.label, { count: bucket.count, amount: amount(bucket.cents) }, bucket.count) }}</p>
              <template v-if="bucket.rows?.length">
                <p v-if="bucket.rows.length < bucket.count" class="text-muted-foreground">
                  {{ t('quickbooksBackupOpenRows', { shown: bucket.rows.length, count: bucket.count }) }}
                </p>
                <div class="min-w-0 overflow-x-auto">
                  <table class="ui-table min-w-[36rem]" :aria-label="t(bucket.label, { count: bucket.count, amount: amount(bucket.cents) }, bucket.count)">
                    <thead>
                      <tr>
                        <th v-if="hasAccountNames(bucket.rows)" scope="col">{{ t('quickbooksBackupOpenAccount') }}</th>
                        <th scope="col">{{ t('quickbooksBackupOpenParty') }}</th>
                        <th scope="col">{{ t('quickbooksBackupOpenDate') }}</th>
                        <th scope="col" class="text-right">{{ t('quickbooksBackupOpenBalance') }}</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr v-for="row in visibleBucketRows(bucket.rows, bucketKey(entry.kind, bucket.label))" :key="row.group_id" class="border-t border-border">
                        <td v-if="hasAccountNames(bucket.rows)" class="break-words">{{ accountLabel(row) }}</td>
                        <td class="break-words">
                          {{ row.party_name || '—' }}<span class="whitespace-nowrap text-muted-foreground">{{ ' ' + t('quickbooksBackupOpenPartyId', { id: row.party_id }) }}</span>
                          <span v-if="row.reference" class="block text-xs text-muted-foreground">{{ row.reference }}</span>
                        </td>
                        <td>
                          <span class="whitespace-nowrap">{{ row.date }}</span>
                          <span v-if="row.due_date" class="block text-xs text-muted-foreground">{{ t('quickbooksBackupOpenDue') }} {{ row.due_date }}</span>
                        </td>
                        <td class="text-right tabular-nums">
                          <span class="whitespace-nowrap">{{ amount(row.balance_cents) }}</span>
                          <span class="block text-xs font-normal text-muted-foreground">{{ t('quickbooksBackupOpenOriginalInline', { amount: amount(row.original_cents) }) }}</span>
                          <span v-if="row.has_unresolved_links" class="block text-xs font-normal text-muted-foreground">
                            {{ t('quickbooksBackupOpenUnresolvedRow') }}
                          </span>
                        </td>
                      </tr>
                    </tbody>
                  </table>
                </div>
                <UiPagination v-if="bucketPages(bucket.rows.length) > 1" class="justify-end"
                  :page="bucketPage(bucketKey(entry.kind, bucket.label))"
                  :pages="bucketPages(bucket.rows.length)"
                  :label="t(bucket.label, { count: bucket.count, amount: amount(bucket.cents) }, bucket.count)"
                  @change="setBucketPage(bucketKey(entry.kind, bucket.label), $event)" />
              </template>
            </div>
            <ul v-if="entry.details.length" class="text-muted-foreground">
              <li v-for="detail in entry.details" :key="detail.key">
                {{ t('quickbooksBackupOpenDiagnostic_' + detail.key, { count: detail.count }) }}
              </li>
            </ul>
          </template>
          <p v-else>{{ t('quickbooksBackupOpenUnavailable') }}</p>
        </section>
      </template>
      <details v-if="visibleDetails.length">
        <summary class="cursor-pointer">{{ t('quickbooksBackupOpenDiagnosticTitle') }}</summary>
        <ul class="text-muted-foreground">
          <li v-for="key in visibleDetails" :key="key">
            {{ t('quickbooksBackupOpenDiagnostic_' + key, { count: balances[key] }) }}
          </li>
        </ul>
      </details>
    </div>
  </details>
</template>
