<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { settingsApi, type LegalDocumentRow, type SettingsApi } from '@/settings/api'

const props = defineProps<{ api?: SettingsApi }>()
const api = props.api ?? settingsApi
const { t } = useI18n()

const documents = ref<LegalDocumentRow[]>([])
const loading = ref(true)
const error = ref('')

onMounted(async () => {
  try {
    documents.value = await api.getLegal()
  } catch {
    error.value = t('settingsLoadFailed')
  } finally {
    loading.value = false
  }
})

function acceptedText(document: LegalDocumentRow): string {
  if (!document.requires_acceptance) return ''
  if (!document.accepted_at) return t('settingsLegalNotAccepted')
  const date = new Date(document.accepted_at)
  return t('settingsLegalAcceptedOn', {
    date: Number.isNaN(date.getTime()) ? document.accepted_at : date.toLocaleDateString('en-US', { year: 'numeric', month: 'long', day: 'numeric' }),
  })
}
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <h2 class="text-base font-semibold">{{ t('settingsLegal') }}</h2>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('settingsLegalIntro') }}</p>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <ul v-if="!loading && documents.length" class="mt-6 max-w-2xl divide-y divide-border rounded-lg border border-border bg-card" data-testid="legal-documents">
      <li v-for="document in documents" :key="document.key" class="flex flex-wrap items-start justify-between gap-3 px-4 py-4">
        <div>
          <a :href="document.url" target="_blank" rel="noopener noreferrer" class="font-medium text-primary underline-offset-2 hover:underline">
            {{ document.title }}
          </a>
          <p v-if="document.requires_acceptance" class="mt-1 text-sm text-muted-foreground">
            {{ acceptedText(document) }}
          </p>
          <UiBadge v-if="document.stale" tone="warning" class="mt-1">
            {{ t('settingsLegalUpdated') }}
          </UiBadge>
        </div>
      </li>
    </ul>
    </SettingsLayout>
  </AppShell>
</template>
