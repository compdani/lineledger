<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksBackupJournal } from './api'
import { quickBooksNativeTypeLabel } from './nativeType'

const props = defineProps<{ journal: QuickBooksBackupJournal }>()

const { t } = useI18n()
const pageSize = 20
const page = ref(1)
const groups = computed(() => props.journal.splits.groups ?? [])
const pages = computed(() => Math.max(1, Math.ceil(groups.value.length / pageSize)))
const visibleGroups = computed(() => groups.value.slice((page.value - 1) * pageSize, page.value * pageSize))

function signedAmount(cents: number): string {
  return `${cents > 0 ? '+' : ''}${formatCents(cents)}`
}

function nativeType(code?: string): string {
  return quickBooksNativeTypeLabel((key) => String(t(key)), code)
}
</script>

<template>
  <details class="min-w-0 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">
      {{ t('quickbooksBackupJournalTitle') }}
      <span class="font-normal text-muted-foreground"> · {{ t('quickbooksBackupJournalCounts', { groups: journal.splits.decoded_groups, splits: journal.splits.decoded_splits }) }}</span>
    </summary>
    <div class="mt-2 space-y-3">
      <p>{{ t('quickbooksBackupJournalNotice') }}</p>
      <div class="text-muted-foreground">
        <p v-if="journal.splits.limited">{{ t('quickbooksBackupJournalSplitLimit') }}</p>
        <template v-else>
          <p>{{ t('quickbooksBackupJournalCounts', { groups: journal.splits.decoded_groups, splits: journal.splits.decoded_splits }) }}</p>
          <p v-if="journal.splits.decoded_groups">
            {{ t('quickbooksBackupJournalClassCounts', {
              posting: journal.splits.posting_groups,
              nonposting: journal.splits.nonposting_groups,
              unresolved: journal.splits.unresolved_groups,
            }) }}
          </p>
          <p v-if="journal.splits.invalid_records">
            {{ t('quickbooksBackupJournalRejectedSplits', { count: journal.splits.invalid_records }) }}
          </p>
        </template>
        <p v-if="journal.splits.opaque_records">
          {{ t('quickbooksBackupJournalOpaqueSplits', { count: journal.splits.opaque_records }) }}
        </p>
        <p v-if="journal.samples_omitted">{{ t('quickbooksBackupJournalSamplesOmitted') }}</p>
        <p v-if="journal.documents?.limited">{{ t('quickbooksBackupJournalDocumentLimit') }}</p>
        <p v-else-if="journal.documents && (journal.documents.matched || journal.documents.rejected || journal.documents.unknown_kinds)">
          {{ t('quickbooksBackupJournalDocumentCounts', {
            matched: journal.documents.matched,
            rejected: journal.documents.rejected,
            unknown: journal.documents.unknown_kinds,
          }) }}
        </p>
      </div>
      <p v-if="journal.splits.groups?.length">
        {{ t('quickbooksBackupJournalGroupsShown', { shown: journal.splits.groups.length, total: journal.splits.decoded_groups }) }}
      </p>
      <details v-for="group in visibleGroups" :key="group.id" class="rounded-md border border-border px-3 py-2">
        <summary class="cursor-pointer">
          {{ t('quickbooksBackupJournalGroup', {
            id: group.id, date: group.date, classification: t('quickbooksBackupJournalClass_' + group.classification),
          }) }}
        </summary>
        <p v-if="group.journal_number || group.document_type || group.settlement" class="mt-2">
          <span v-if="group.journal_number">{{ t('quickbooksBackupJournalNumber', { number: group.journal_number }) }}</span>
          <span v-if="group.document_type"> · {{ group.document_type }}</span>
          <span v-if="group.settlement"> · {{ t('quickbooksBackupJournalSettlement_' + group.settlement) }}</span>
        </p>
        <p class="my-2">{{ t('quickbooksBackupJournalSplitsShown', { shown: group.splits.length, total: group.split_count }) }}</p>
        <div class="overflow-x-auto">
          <table class="ui-table">
            <thead>
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalSplitId') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalAccount') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupJournalSplitAmount') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalReference') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalMemo') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalDueDate') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="split in group.splits" :key="split.id" class="border-t border-border">
                <th scope="row" class="px-3 py-2 font-normal">{{ split.id }}</th>
                <td class="break-words px-3 py-2">
                  <template v-if="split.account_name">
                    {{ split.account_name }}
                    <span class="block whitespace-nowrap text-xs text-muted-foreground">
                      {{ t('quickbooksBackupJournalAccountId', { id: split.account_id }) }}
                      <template v-if="split.account_native_type"> · {{ nativeType(split.account_native_type) }}</template>
                    </span>
                  </template>
                  <template v-else-if="split.account_id">{{ t('quickbooksBackupJournalAccountUnresolved', { id: split.account_id }) }}</template>
                  <template v-else>—</template>
                </td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ split.cents == null ? '—' : signedAmount(split.cents) }}</td>
                <td class="break-words px-3 py-2">{{ split.reference || '—' }}</td>
                <td class="break-words px-3 py-2">{{ split.memo || '—' }}</td>
                <td class="whitespace-nowrap px-3 py-2">{{ split.due_date || '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </details>
      <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :label="t('quickbooksBackupJournalTitle')" @change="page = $event" />
      <details class="rounded-md border border-border px-3 py-2">
        <summary class="cursor-pointer">{{ t('quickbooksBackupJournalApplicationTitle') }}</summary>
        <p v-if="journal.applications.limited" class="my-2">{{ t('quickbooksBackupJournalLinkLimit') }}</p>
        <template v-else-if="!journal.splits.limited">
          <p class="my-2">
            {{ t('quickbooksBackupJournalApplicationCounts', {
              receivable: journal.applications.receivable_payments, payable: journal.applications.payable_payments,
              credits: journal.applications.vendor_credits,
            }) }}
          </p>
          <p v-if="journal.applications.unclassified_pairs">
            {{ t('quickbooksBackupJournalUnclassifiedPairs', { count: journal.applications.unclassified_pairs }) }}
          </p>
          <p v-if="journal.applications.supplemental_pairs">
            {{ t('quickbooksBackupJournalSupplementalPairs', { count: journal.applications.supplemental_pairs }) }}
          </p>
        </template>
        <p v-if="journal.applications.invalid_records">
          {{ t('quickbooksBackupJournalRejectedLinks', { count: journal.applications.invalid_records }) }}
        </p>
        <p v-if="journal.applications.opaque_records">
          {{ t('quickbooksBackupJournalOpaqueLinks', { count: journal.applications.opaque_records }) }}
        </p>
        <template v-if="journal.applications.samples?.length">
          <p class="my-2">{{ t('quickbooksBackupJournalApplicationsShown', {
            shown: journal.applications.samples.length,
            total: journal.applications.receivable_payments + journal.applications.payable_payments + journal.applications.vendor_credits,
          }) }}</p>
          <div class="overflow-x-auto">
            <table class="ui-table">
              <thead>
                <tr>
                  <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalApplicationKind') }}</th>
                  <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalApplicationDate') }}</th>
                  <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalApplicationDocument') }}</th>
                  <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalApplicationRelated') }}</th>
                  <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupJournalApplicationAmount') }}</th>
                  <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupJournalApplicationId') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="link in journal.applications.samples" :key="link.id" class="border-t border-border">
                  <th scope="row" class="px-3 py-2 font-normal">{{ t('quickbooksBackupJournalApplicationKind_' + link.kind) }}</th>
                  <td class="whitespace-nowrap px-3 py-2">{{ link.date }}</td>
                  <td class="whitespace-nowrap px-3 py-2">{{ link.document_group_id }} / {{ link.document_split_id }}</td>
                  <td class="whitespace-nowrap px-3 py-2">{{ link.related_group_id }} / {{ link.related_split_id }}</td>
                  <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ signedAmount(link.cents) }}</td>
                  <td class="whitespace-nowrap px-3 py-2">{{ link.id }} / {{ link.reciprocal_id }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </details>
    </div>
  </details>
</template>
