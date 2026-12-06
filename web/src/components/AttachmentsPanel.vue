<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  attachmentsApi,
  AttachmentsApiError,
  type AttachmentDocumentType,
  type AttachmentItem,
  type AttachmentsApi,
} from '@/attachments/api'

const props = withDefaults(defineProps<{
  documentType: AttachmentDocumentType
  documentId: number
  slug: string
  compact?: boolean
  api?: AttachmentsApi
}>(), { compact: false })

const api = computed(() => props.api ?? attachmentsApi)
const items = ref<AttachmentItem[]>([])
const loading = ref(false)
const loaded = ref(false)
const open = ref(!props.compact)
const uploading = ref(false)
const progress = ref(0)
const error = ref('')
const confirmingId = ref<string | null>(null)
const ACCEPT = '.pdf,.png,.jpg,.jpeg,.webp,.gif,.doc,.docx,.xls,.xlsx'

function readableError(cause: unknown): string {
  if (cause instanceof AttachmentsApiError) {
    return cause.message
  }
  if (cause instanceof Error && cause.message) {
    return cause.message
  }
  return 'The attachment request failed. Try again.'
}

async function load(): Promise<void> {
  if (loading.value) {
    return
  }
  loading.value = true
  error.value = ''
  try {
    items.value = await api.value.list(props.slug, props.documentType, props.documentId)
    loaded.value = true
  } catch (cause) {
    error.value = readableError(cause)
  } finally {
    loading.value = false
  }
}

function toggle(): void {
  if (open.value) {
    open.value = false
    return
  }
  open.value = true
  if (!loaded.value) {
    void load()
  }
}

async function onFilesChanged(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  if (!files.length || uploading.value) {
    return
  }
  uploading.value = true
  progress.value = 0
  error.value = ''
  try {
    const created = await api.value.upload(
      props.slug,
      props.documentType,
      props.documentId,
      files,
      (next) => {
        progress.value = next.total > 0 ? Math.min(100, Math.round((next.loaded / next.total) * 100)) : 0
      },
    )
    items.value = [...created, ...items.value]
    loaded.value = true
  } catch (cause) {
    error.value = readableError(cause)
  } finally {
    uploading.value = false
    progress.value = 0
  }
}

async function remove(item: AttachmentItem): Promise<void> {
  error.value = ''
  try {
    await api.value.remove(props.slug, item.id)
    items.value = items.value.filter((row) => row.id !== item.id)
    confirmingId.value = null
  } catch (cause) {
    error.value = readableError(cause)
  }
}

async function download(item: AttachmentItem): Promise<void> {
  error.value = ''
  try {
    const downloaded = await api.value.download(props.slug, item.id)
    const url = URL.createObjectURL(downloaded.blob)
    const link = document.createElement('a')
    link.href = url
    link.download = downloaded.filename
    document.body.appendChild(link)
    link.click()
    link.remove()
    window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
  } catch (cause) {
    error.value = readableError(cause)
  }
}

function humanSize(bytes: number): string {
  if (bytes >= 1_048_576) {
    return `${(bytes / 1_048_576).toFixed(1)} MB`
  }
  if (bytes >= 1024) {
    return `${Math.round(bytes / 1024)} KB`
  }
  return `${bytes} B`
}

onMounted(() => {
  if (!props.compact) {
    void load()
  }
})
</script>

<template>
  <div class="text-sm" data-testid="attachments-panel">
    <button
      v-if="compact"
      type="button"
      class="inline-flex h-8 items-center justify-center rounded-md border border-border bg-card px-3 text-xs font-medium"
      :aria-expanded="open"
      data-testid="attachments-toggle"
      @click="toggle"
    >
      {{ open ? 'Hide attachments' : 'Attachments' }}<span v-if="loaded"> ({{ items.length }})</span>
    </button>

    <div v-if="open" class="space-y-3 rounded-lg border border-border p-3" :class="compact ? 'mt-2 min-w-64' : ''">
      <div class="flex items-center justify-between gap-2">
        <h3 class="font-medium">Attachments</h3>
        <span v-if="items.length" class="text-xs text-muted-foreground">{{ items.length }}</span>
      </div>

      <p v-if="loading" class="text-xs text-muted-foreground" role="status">Loading attachments…</p>
      <p v-else-if="!items.length" class="text-xs text-muted-foreground">No attachments yet.</p>

      <ul v-else class="space-y-2">
        <li
          v-for="item in items"
          :key="item.id"
          class="flex flex-wrap items-center gap-2"
          :data-testid="`attachment-row-${item.id}`"
        >
          <button
            type="button"
            class="min-w-0 flex-1 truncate text-left text-primary underline-offset-2 hover:underline"
            :title="item.original_filename"
            @click="download(item)"
          >{{ item.original_filename }}</button>
          <span class="shrink-0 text-xs text-muted-foreground">{{ humanSize(item.size_bytes) }}</span>
          <template v-if="confirmingId === item.id">
            <span class="text-xs">Remove this attachment?</span>
            <button
              type="button"
              class="rounded-md border border-destructive px-2 py-0.5 text-xs text-destructive"
              :data-testid="`attachment-confirm-${item.id}`"
              @click="remove(item)"
            >Remove</button>
            <button
              type="button"
              class="rounded-md border border-border px-2 py-0.5 text-xs"
              @click="confirmingId = null"
            >Cancel</button>
          </template>
          <button
            v-else
            type="button"
            class="rounded-md border border-border px-2 py-0.5 text-xs"
            :data-testid="`attachment-remove-${item.id}`"
            @click="confirmingId = item.id"
          >Remove</button>
        </li>
      </ul>

      <div>
        <label class="block text-xs font-medium">
          Add files
          <input
            type="file"
            multiple
            :accept="ACCEPT"
            class="mt-1 block w-full text-xs"
            data-testid="attachment-input"
            :disabled="uploading"
            @change="onFilesChanged"
          />
        </label>
        <p class="mt-1 text-xs text-muted-foreground">
          PDF, image, Word or Excel up to 10 MB each.
        </p>
      </div>

      <div v-if="uploading" class="space-y-1" role="status">
        <progress class="w-full" :value="progress" max="100" data-testid="attachment-progress"></progress>
        <p class="text-xs text-muted-foreground">Uploading… {{ progress }}%</p>
      </div>

      <p v-if="error" role="alert" class="rounded-md border border-destructive bg-danger-bg px-2 py-1 text-xs">
        {{ error }}
      </p>
    </div>
  </div>
</template>
