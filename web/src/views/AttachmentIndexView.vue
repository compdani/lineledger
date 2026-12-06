<script setup lang="ts">
import { identifierLabel } from '@/format'
import UiModal from '@/components/ui/UiModal.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { attachmentsApi, type AttachmentsApi } from '@/attachments/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  DocumentsApiError,
  foldersApi,
  type AttachmentPage,
  type FolderFile,
  type FoldersApi,
} from '@/documents/foldersApi'

const props = defineProps<{ api?: FoldersApi; attachments?: AttachmentsApi }>()
const api = props.api ?? foldersApi
const filesApi = props.attachments ?? attachmentsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const page = ref<AttachmentPage>({ items: [], total: 0, page: 1, per_page: 25 })
const search = ref('')
const loading = ref(true)
const errorText = ref('')
const statusText = ref('')
const editing = ref<FolderFile | null>(null)
const description = ref('')
let searchTimer: ReturnType<typeof setTimeout> | null = null

async function load(pageNumber = 1): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    page.value = await api.attachmentIndex(slug.value, search.value, pageNumber)
  } catch (error) {
    errorText.value = error instanceof DocumentsApiError ? error.message : t('documentsLoadError')
  } finally {
    loading.value = false
  }
}

function scheduleSearch(): void {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => void load(1), 250)
}

function openDescription(file: FolderFile): void {
  editing.value = file
  description.value = file.description
}

async function saveDescription(): Promise<void> {
  if (!editing.value) return
  try {
    await api.updateDescription(slug.value, editing.value.id, description.value)
    statusText.value = t('attachmentDescriptionSaved')
    editing.value = null
    await load(page.value.page)
  } catch (error) {
    errorText.value = error instanceof DocumentsApiError ? error.message : t('documentsSaveError')
  }
}

async function download(file: FolderFile): Promise<void> {
  try {
    const downloaded = await filesApi.download(slug.value, file.id)
    const url = URL.createObjectURL(downloaded.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = downloaded.filename
    anchor.click()
    setTimeout(() => URL.revokeObjectURL(url), 30_000)
  } catch {
    errorText.value = t('documentsDownloadError')
  }
}

function sourceTarget(file: FolderFile): { name: string; params: Record<string, string> } | null {
  const names: Record<string, string> = {
    invoice: 'sales-invoices-show',
    bill: 'purchases-bills-show',
    credit_memo: 'credit-memos-show',
    vendor_credit: 'vendor-credits-show',
    expense: 'expenses-show',
    inbox_item: 'inbox-item',
    asset: 'accounting-assets-show',
    tax_return: 'tax-returns-show',
  }
  const name = names[file.document_type]
  return name ? { name, params: { company: slug.value, id: String(file.document_id) } } : null
}

function sourceNumber(file: FolderFile): string {
  return file.document_label?.trim() || `#${file.document_id}`
}

function sourceLabel(file: FolderFile): string {
  const labels: Record<string, string> = {
    invoice: t('invoicesTitle'),
    bill: t('billsTitle'),
    credit_memo: t('creditMemosTitle'),
    vendor_credit: t('vendorCreditsTitle'),
    expense: t('expensesTitle'),
    inbox_item: t('inboxTitle'),
    asset: t('fixedAssetsTitle'),
    tax_return: t('taxReturnsTitle'),
    contact: t('contactsTitle'),
  }
  return labels[file.document_type] ?? identifierLabel(file.document_type)
}

function formatSize(bytes: number): string {
  if (bytes >= 1_048_576) return `${(bytes / 1_048_576).toFixed(1)} MB`
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`
  return `${bytes} B`
}

const totalPages = computed(() => Math.max(1, Math.ceil(page.value.total / page.value.per_page)))
watch(() => route.params.company, () => void load(1))
onMounted(() => load(1))
</script>

<template>
  <AppShell>
    <section class="w-full">
      <div class="mb-6 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('attachmentIndexHeading') }}</h1>
          <p class="text-sm text-muted-foreground">{{ t('attachmentIndexIntro') }}</p>
        </div>
        <RouterLink
          :to="{ name: 'documents', params: { company: slug } }"
          class="ui-button ui-button-outline ui-button-sm"
        >
          {{ t('documentsRepository') }}
        </RouterLink>
      </div>

      <Notice v-if="errorText && !(editing)" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />

      <label class="mb-4 block max-w-md">
        <span class="sr-only">{{ t('attachmentSearchLabel') }}</span>
        <input
          v-model="search"
          type="search"
          class="ui-field px-3 py-1.5 text-sm"
          :placeholder="t('attachmentSearchPlaceholder')"
          data-testid="attachment-search"
          @input="scheduleSearch"
        />
      </label>

      <div class="ui-card overflow-x-auto min-w-0">
        <table class="ui-table min-w-[36rem]">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('documentsFile') }}</th>
              <th class="px-4 py-2 text-left">{{ t('documentsDescription') }}</th>
              <th class="px-4 py-2 text-left">{{ t('attachmentAttachedTo') }}</th>
              <th class="px-4 py-2 text-left">{{ t('documentsUploadedBy') }}</th>
              <th class="px-4 py-2 text-right">{{ t('date') }}</th>
              <th class="px-4 py-2 text-right">{{ t('documentsSize') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-if="loading">
              <td colspan="6" class="px-4 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('loading') }}</td>
            </tr>
            <tr v-else-if="page.items.length === 0">
              <td colspan="6" class="px-4 py-8 text-center text-muted-foreground wrap-anywhere">{{ t('attachmentIndexEmpty') }}</td>
            </tr>
            <tr v-for="file in page.items" v-else :key="file.id" data-testid="attachment-row">
              <td class="px-4 py-2 wrap-anywhere">
                <button type="button" class="text-left font-medium hover:underline" @click="download(file)">
                  {{ file.original_filename }}
                </button>
              </td>
              <td class="px-4 py-2 wrap-anywhere">
                <button type="button" class="text-left hover:underline" data-testid="attachment-description" @click="openDescription(file)">
                  {{ file.description || t('attachmentAddDescription') }}
                </button>
              </td>
              <td class="px-4 py-2 wrap-anywhere">
                <span class="text-muted-foreground">{{ sourceLabel(file) }}</span>
                <RouterLink
                  v-if="sourceTarget(file)"
                  :to="sourceTarget(file)!"
                  class="ml-1 font-mono underline"
                >
                  {{ sourceNumber(file) }}
                </RouterLink>
                <span v-else class="ml-1 font-mono">{{ sourceNumber(file) }}</span>
              </td>
              <td class="px-4 py-2 text-muted-foreground wrap-anywhere">{{ file.uploaded_by_name || '—' }}</td>
              <td class="px-4 py-2 text-right whitespace-nowrap">{{ file.created.slice(0, 10) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap">{{ formatSize(file.size_bytes) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="mt-4 flex items-center justify-between text-sm">
        <span class="text-muted-foreground">{{ t('attachmentTotal', { count: page.total }) }}</span>
        <div class="flex items-center gap-2">
          <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page.page <= 1" @click="load(page.page - 1)">
            {{ t('previous') }}
          </button>
          <span>{{ page.page }} / {{ totalPages }}</span>
          <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page.page >= totalPages" @click="load(page.page + 1)">
            {{ t('next') }}
          </button>
        </div>
      </div>

      <UiModal v-if="editing" open :label="t('attachmentEditDescription')" class="max-w-md" @close="editing = null">
        <div class="p-4">
          <h2 class="mb-2 font-medium">{{ t('attachmentEditDescription') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <textarea v-model="description" rows="3" class="ui-field max-w-md px-3 py-1.5" data-testid="attachment-description-input" />
          <div class="mt-3 flex gap-2">
            <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="editing = null">{{ t('cancel') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="attachment-description-submit" @click="saveDescription">
              {{ t('save') }}
            </button>
          </div>
        </div>
      </UiModal>
    </section>
  </AppShell>
</template>
