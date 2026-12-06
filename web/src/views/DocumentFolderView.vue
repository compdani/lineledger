<script setup lang="ts">
import BankingActionsMenu from '@/components/BankingActionsMenu.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { attachmentsApi, AttachmentsApiError, type AttachmentsApi } from '@/attachments/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  DocumentsApiError,
  foldersApi,
  type FolderFile,
  type FolderView,
  type FoldersApi,
} from '@/documents/foldersApi'

const props = defineProps<{ api?: FoldersApi; attachments?: AttachmentsApi }>()
const api = props.api ?? foldersApi
const filesApi = props.attachments ?? attachmentsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const folderID = computed(() => Number(route.params.id ?? 0))

const view = ref<FolderView | null>(null)
const loading = ref(true)
const errorText = ref('')
const statusText = ref('')
const busy = ref(false)
const uploadFilesInput = ref<File[]>([])
const uploadInputKey = ref(0)

const renameOpen = ref(false)
const renameName = ref('')
const shareOpen = ref(false)
const shareIDs = ref<string[]>([])
const subfolderOpen = ref(false)
const subfolderName = ref('')
const fileEditOpen = ref(false)
const editingFile = ref<FolderFile | null>(null)
const editName = ref('')
const editDescription = ref('')

const visibleSubfolders = computed(() => view.value?.subfolders ?? [])
const files = computed(() => view.value?.files ?? [])

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    view.value = await api.get(slug.value, folderID.value)
  } catch (error) {
    errorText.value = error instanceof DocumentsApiError ? error.message : t('documentsLoadError')
  } finally {
    loading.value = false
  }
}

function describe(error: unknown): string {
  if (error instanceof DocumentsApiError || error instanceof AttachmentsApiError) {
    return error.message
  }
  return t('documentsSaveError')
}

async function upload(): Promise<void> {
  if (uploadFilesInput.value.length === 0) return
  busy.value = true
  statusText.value = ''
  try {
    await filesApi.upload(slug.value, 'document_folder', folderID.value, uploadFilesInput.value, () => {})
    uploadFilesInput.value = []
    uploadInputKey.value += 1
    statusText.value = t('documentsUploaded')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  } finally {
    busy.value = false
  }
}

function onFilesChosen(event: Event): void {
  const target = event.target as HTMLInputElement
  uploadFilesInput.value = Array.from(target.files ?? [])
}

async function download(file: FolderFile, inline = false): Promise<void> {
  try {
    const downloaded = await filesApi.download(slug.value, file.id)
    const url = URL.createObjectURL(downloaded.blob)
    if (inline) {
      window.open(url, '_blank', 'noopener')
    } else {
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = downloaded.filename
      anchor.click()
    }
    setTimeout(() => URL.revokeObjectURL(url), 30_000)
  } catch (error) {
    errorText.value = describe(error)
  }
}

async function removeFile(file: FolderFile): Promise<void> {
  if (!window.confirm(t('documentsRemoveConfirm', { name: file.original_filename }))) return
  try {
    await filesApi.remove(slug.value, file.id)
    statusText.value = t('documentsRemoved')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  }
}

function openFileEdit(file: FolderFile): void {
  editingFile.value = file
  editName.value = file.original_filename
  editDescription.value = file.description
  fileEditOpen.value = true
}

async function saveFile(): Promise<void> {
  if (!editingFile.value) return
  try {
    await api.updateFile(slug.value, folderID.value, editingFile.value.id, {
      original_filename: editName.value,
      description: editDescription.value,
    })
    fileEditOpen.value = false
    statusText.value = t('documentsFileUpdated')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  }
}

function openRename(): void {
  renameName.value = view.value?.folder.name ?? ''
  renameOpen.value = true
}

async function rename(): Promise<void> {
  try {
    await api.update(slug.value, folderID.value, { name: renameName.value })
    renameOpen.value = false
    statusText.value = t('documentsRenamed')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  }
}

function openShare(): void {
  shareIDs.value = [...(view.value?.folder.viewer_members ?? [])]
  shareOpen.value = true
}

async function saveSharing(): Promise<void> {
  try {
    await api.update(slug.value, folderID.value, { name: view.value?.folder.name ?? '', viewer_members: shareIDs.value })
    shareOpen.value = false
    statusText.value = t('documentsSharedSaved')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  }
}

function openSubfolder(): void {
  subfolderName.value = ''
  subfolderOpen.value = true
}

async function createSubfolder(): Promise<void> {
  try {
    await api.create(slug.value, { name: subfolderName.value, parent_id: folderID.value })
    subfolderOpen.value = false
    statusText.value = t('documentsFolderCreated')
    await load()
  } catch (error) {
    errorText.value = describe(error)
  }
}

async function removeFolder(): Promise<void> {
  if (!window.confirm(t('documentsDeleteFolderConfirm'))) return
  try {
    const parent = view.value?.folder.parent_id ?? null
    await api.remove(slug.value, folderID.value)
    if (parent !== null) {
      await router.push({ name: 'documents-folder', params: { company: slug.value, id: parent } })
    } else {
      await router.push({ name: 'documents', params: { company: slug.value } })
    }
  } catch (error) {
    errorText.value = describe(error)
  }
}

onMounted(load)
</script>

<template>
  <AppShell>
    <section class="w-full">
      <nav class="mb-2 flex flex-wrap items-center gap-1 text-sm text-muted-foreground" :aria-label="t('documentsBreadcrumb')">
        <RouterLink :to="{ name: 'documents', params: { company: slug } }" class="hover:underline">
          {{ t('documentsHeading') }}
        </RouterLink>
        <span v-for="crumb in view?.breadcrumb ?? []" :key="crumb.id">
          <span class="px-1">/</span>
          <RouterLink
            v-if="crumb.visible"
            :to="{ name: 'documents-folder', params: { company: slug, id: crumb.id } }"
            class="hover:underline"
          >
            {{ crumb.name }}
          </RouterLink>
          <span v-else>{{ crumb.name }}</span>
        </span>
      </nav>

      <div class="mb-6 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div class="flex items-center gap-2">
          <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ view?.folder.name ?? t('loading') }}</h1>
          <span v-if="view?.folder.shared" class="rounded bg-muted px-2 py-0.5 text-xs">{{ t('documentsShared') }}</span>
        </div>
        <BankingActionsMenu v-if="view?.can_manage" label="Actions" data-testid="folder-actions">
          <button type="button" class="ui-menu-item" data-testid="new-subfolder-button" @click="openSubfolder">
            {{ t('documentsNewSubfolder') }}
          </button>
          <button type="button" class="ui-menu-item" data-testid="rename-folder-button" @click="openRename">
            {{ t('documentsRename') }}
          </button>
          <button type="button" class="ui-menu-item" data-testid="share-folder-button" @click="openShare">
            {{ t('documentsShare') }}
          </button>
          <button type="button" class="ui-menu-item text-destructive" data-testid="delete-folder-button" @click="removeFolder">
            {{ t('documentsDeleteFolder') }}
          </button>
        </BankingActionsMenu>
      </div>

      <Notice v-if="errorText && !(renameOpen || shareOpen || subfolderOpen || fileEditOpen)" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />

      <div v-if="loading" class="py-8 text-sm text-muted-foreground">{{ t('loading') }}</div>
      <template v-else-if="view">
        <div v-if="visibleSubfolders.length" class="mb-6 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <RouterLink
            v-for="child in visibleSubfolders"
            :key="child.id"
            :to="{ name: 'documents-folder', params: { company: slug, id: child.id } }"
            class="rounded-lg border border-border p-4 hover:bg-muted"
            data-testid="subfolder-card"
          >
            <span class="flex items-center gap-2 font-medium"><UiIcon name="folder" class="size-5 shrink-0 text-amber-500" />{{ child.name }}</span>
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('documentsFileCount', { count: child.file_count }) }}</span>
          </RouterLink>
        </div>

        <div class="ui-card space-y-2 p-4" data-testid="folder-files">
          <h2 class="text-sm font-semibold">{{ t('documentsFiles') }}</h2>
          <p v-if="files.length === 0" class="text-sm text-muted-foreground">{{ t('documentsNoFiles') }}</p>
          <div
            v-for="file in files"
            :key="file.id"
            class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border px-3 py-2"
            data-testid="document-row"
          >
            <div class="min-w-0">
              <button type="button" class="truncate text-left font-medium hover:underline" @click="download(file, file.inline_viewable)">
                {{ file.original_filename }}
              </button>
              <p class="text-xs text-muted-foreground">
                {{ file.description || t('documentsNoDescription') }} · {{ file.uploaded_by_name || t('documentsUnknownUploader') }}
              </p>
            </div>
            <div class="flex items-center gap-2">
              <button type="button" class="text-sm hover:underline" @click="download(file)">
                {{ t('download') }}
              </button>
              <template v-if="view?.can_manage">
                <button type="button" class="text-sm hover:underline" data-testid="document-edit" @click="openFileEdit(file)">
                  {{ t('edit') }}
                </button>
                <button type="button" class="text-sm text-destructive hover:underline" data-testid="document-remove" @click="removeFile(file)">
                  {{ t('remove') }}
                </button>
              </template>
            </div>
          </div>

          <template v-if="view?.can_manage">
            <h2 class="pt-2 text-sm font-semibold">{{ t('documentsAddFiles') }}</h2>
            <p class="text-xs text-muted-foreground">{{ t('documentsUploadHint') }}</p>
            <input
              :key="uploadInputKey"
              type="file"
              multiple
              class="block w-full text-sm"
              accept=".pdf,.png,.jpg,.jpeg,.webp,.gif,.doc,.docx,.xls,.xlsx,.csv,.txt,.ppt,.pptx,.odt,.ods"
              data-testid="document-input"
              @change="onFilesChosen"
            />
            <button
              v-if="uploadFilesInput.length"
              type="button"
              class="ui-button ui-button-primary ui-button-sm w-fit"
              :disabled="busy"
              data-testid="document-upload"
              @click="upload"
            >
              {{ t('documentsUploadCount', { count: uploadFilesInput.length }) }}
            </button>
          </template>
        </div>
      </template>

      <UiModal v-if="renameOpen" open :label="t('documentsRename')" class="max-w-md" @close="renameOpen = false">
        <div class="p-4">
          <h2 class="mb-2 font-medium">{{ t('documentsRename') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <input v-model="renameName" class="ui-field max-w-md px-3 py-1.5" data-testid="rename-input" />
          <div class="mt-3 flex gap-2">
            <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="renameOpen = false">{{ t('cancel') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="rename-submit" @click="rename">
              {{ t('save') }}
            </button>
          </div>
        </div>
      </UiModal>

      <UiModal v-if="shareOpen" open :label="t('documentsShare')" class="max-w-md" @close="shareOpen = false">
        <div class="p-4">
          <h2 class="mb-1 font-medium">{{ t('documentsShare') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <p class="mb-3 text-sm text-muted-foreground">{{ t('documentsShareHint') }}</p>
          <label v-for="member in view?.member_options ?? []" :key="member.id" class="flex items-center gap-2 text-sm">
            <input v-model="shareIDs" type="checkbox" :value="member.id" />
            {{ member.name }}
          </label>
          <div class="mt-3 flex gap-2">
            <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="shareOpen = false">{{ t('cancel') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="share-submit" @click="saveSharing">
              {{ t('save') }}
            </button>
          </div>
        </div>
      </UiModal>

      <UiModal v-if="subfolderOpen" open :label="t('documentsNewSubfolder')" class="max-w-md" @close="subfolderOpen = false">
        <div class="p-4">
          <h2 class="mb-2 font-medium">{{ t('documentsNewSubfolder') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <input v-model="subfolderName" class="ui-field max-w-md px-3 py-1.5" data-testid="subfolder-name-input" />
          <div class="mt-3 flex gap-2">
            <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="subfolderOpen = false">{{ t('cancel') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="create-subfolder-submit" @click="createSubfolder">
              {{ t('create') }}
            </button>
          </div>
        </div>
      </UiModal>

      <UiModal v-if="fileEditOpen" open :label="t('documentsEditFile')" class="max-w-md" @close="fileEditOpen = false">
        <div class="p-4">
          <h2 class="mb-2 font-medium">{{ t('documentsEditFile') }}</h2>
          <Notice v-if="errorText" kind="error" :message="errorText" class="my-2" />
          <label class="mb-1 block text-sm" for="file-name">{{ t('documentsFileName') }}</label>
          <input id="file-name" v-model="editName" class="ui-field max-w-md px-3 py-1.5" data-testid="file-name-input" />
          <label class="mb-1 mt-3 block text-sm" for="file-description">{{ t('documentsDescription') }}</label>
          <textarea
            id="file-description"
            v-model="editDescription"
            rows="3"
            class="ui-field max-w-md px-3 py-1.5"
            data-testid="file-description-input"
          />
          <div class="mt-3 flex gap-2">
            <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="fileEditOpen = false">{{ t('cancel') }}</button>
            <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="file-save-submit" @click="saveFile">
              {{ t('save') }}
            </button>
          </div>
        </div>
      </UiModal>
    </section>
  </AppShell>
</template>
