<script setup lang="ts">
import { identifierLabel } from '@/format'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { inboxApi, InboxApiError, type InboxApi, type InboxItem } from '@/documents/inboxApi'

const props = defineProps<{ api?: InboxApi }>()
const api = props.api ?? inboxApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const items = ref<InboxItem[]>([])
const loading = ref(true)
const errorText = ref('')
const statusText = ref('')
const uploading = ref(false)
const chosen = ref<File[]>([])
const inputKey = ref(0)
const POLL_INTERVAL_MS = 3000
let closed = false
let pollTimer: ReturnType<typeof setTimeout> | null = null

// Laravel polls the inbox every three seconds while OCR is still running, so a
// staged upload moves from Pending to Needs review without a manual reload.
function needsPolling(): boolean {
  return items.value.some((item) => item.status === 'pending' || item.status === 'processing')
}

function stopPolling(): void {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

function schedulePoll(): void {
  stopPolling()
  if (closed || !needsPolling()) return
  pollTimer = setTimeout(() => {
    pollTimer = null
    void load(true)
  }, POLL_INTERVAL_MS)
}

async function load(silent = false): Promise<void> {
  if (!silent) loading.value = true
  if (!silent) errorText.value = ''
  try {
    items.value = await api.list(slug.value)
  } catch (error) {
    if (!silent) {
      errorText.value = error instanceof InboxApiError ? error.message : t('inboxLoadError')
    }
  } finally {
    if (!silent) loading.value = false
    schedulePoll()
  }
}

onUnmounted(() => {
  closed = true
  stopPolling()
})

function onFiles(event: Event): void {
  const target = event.target as HTMLInputElement
  chosen.value = Array.from(target.files ?? [])
}

function onDrop(event: DragEvent): void {
  chosen.value = Array.from(event.dataTransfer?.files ?? [])
  void upload()
}

async function upload(): Promise<void> {
  if (chosen.value.length === 0) return
  uploading.value = true
  statusText.value = ''
  try {
    await api.upload(slug.value, chosen.value)
    chosen.value = []
    inputKey.value += 1
    statusText.value = t('inboxReceived')
    await load()
  } catch (error) {
    errorText.value = error instanceof InboxApiError ? error.message : t('inboxUploadError')
  } finally {
    uploading.value = false
  }
}

async function dismiss(item: InboxItem): Promise<void> {
  try {
    await api.dismiss(slug.value, item.id)
    items.value = items.value.filter((candidate) => candidate.id !== item.id)
    statusText.value = t('inboxDismissed')
  } catch (error) {
    errorText.value = error instanceof InboxApiError ? error.message : t('inboxDismissError')
  }
}

function statusLabel(status: string): string {
  const labels: Record<string, string> = {
    pending: t('inboxStatusPending'),
    processing: t('inboxStatusProcessing'),
    needs_review: t('inboxStatusNeedsReview'),
    promoted: t('inboxStatusPromoted'),
    dismissed: t('inboxStatusDismissed'),
    failed: t('inboxStatusFailed'),
  }
  return labels[status] ?? status
}

function money(item: InboxItem): string {
  const cents = item.extracted?.amount_cents
  if (typeof cents !== 'number') return '—'
  return `${(cents / 100).toFixed(2)} ${item.extracted?.currency ?? ''}`.trim()
}

onMounted(load)
</script>

<template>
  <AppShell>
    <section class="w-full">
      <div class="mb-6">
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('inboxHeading') }}</h1>
        <p class="text-sm text-muted-foreground">{{ t('inboxIntro') }}</p>
      </div>

      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />

      <div class="mb-6 rounded-lg border-2 border-dashed border-border p-6 text-center" data-testid="inbox-dropzone" @dragover.prevent @drop.prevent="onDrop">
        <p class="font-medium">{{ t('inboxDropHeading') }}</p>
        <p class="mb-3 text-xs text-muted-foreground">{{ t('inboxDropHint') }}</p>
        <input
          :key="inputKey"
          type="file"
          multiple
          accept=".pdf,.png,.jpg,.jpeg,.webp,.gif"
          class="mx-auto block text-sm"
          data-testid="inbox-file-input"
          @change="onFiles"
        />
        <button
          v-if="chosen.length"
          type="button"
          class="ui-button ui-button-primary ui-button-sm mt-3"
          :disabled="uploading"
          data-testid="inbox-upload-submit"
          @click="upload"
        >
          {{ t('inboxAddCount', { count: chosen.length }) }}
        </button>
      </div>

      <div class="ui-card overflow-hidden min-w-0">
        <table class="ui-table min-w-[34rem]">
          <thead class="bg-muted text-left text-muted-foreground">
            <tr>
              <th class="px-4 py-2 font-medium">{{ t('documentsFile') }}</th>
              <th class="px-4 py-2 font-medium">{{ t('inboxVendor') }}</th>
              <th class="px-4 py-2 font-medium">{{ t('inboxTotal') }}</th>
              <th class="px-4 py-2 font-medium">{{ t('inboxStatus') }}</th>
              <th class="px-4 py-2"></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-if="loading">
              <td colspan="5" class="px-4 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('loading') }}</td>
            </tr>
            <tr v-else-if="items.length === 0">
              <td colspan="5" class="px-4 py-12 text-center text-muted-foreground wrap-anywhere" data-testid="inbox-empty">{{ t('inboxEmpty') }}</td>
            </tr>
            <tr v-for="item in items" v-else :key="item.id" data-testid="inbox-row">
              <td class="px-4 py-3 wrap-anywhere">
                <div class="font-medium">{{ item.original_filename || t('inboxDocument') }}</div>
                <div class="text-xs text-muted-foreground">{{ identifierLabel(item.source) }}</div>
              </td>
              <td class="px-4 py-3 wrap-anywhere">{{ item.extracted?.vendor || item.suggested_contact_name || '—' }}</td>
              <td class="px-4 py-3 font-mono wrap-anywhere">{{ money(item) }}</td>
              <td class="px-4 py-3 wrap-anywhere">
                <span class="rounded bg-muted px-2 py-0.5 text-xs">{{ statusLabel(item.status) }}</span>
              </td>
              <td class="px-4 py-3 text-right whitespace-nowrap tabular-nums">
                <div class="flex items-center justify-end gap-2">
                  <RouterLink
                    v-if="item.status === 'needs_review' || item.status === 'failed'"
                    :to="{ name: 'inbox-item', params: { company: slug, id: item.id } }"
                    class="ui-button ui-button-primary ui-button-sm text-xs"
                    data-testid="inbox-review-link"
                  >
                    {{ t('inboxReview') }}
                  </RouterLink>
                  <button v-if="item.status !== 'promoted'" type="button" class="text-xs text-muted-foreground hover:underline" data-testid="inbox-dismiss" @click="dismiss(item)">
                    {{ t('inboxDismiss') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </AppShell>
</template>
