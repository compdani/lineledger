<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import OnboardingLayout from '@/components/OnboardingLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { backups, type BackupOperation } from '@/backups/api'

const router = useRouter()
const file = ref<File>()
const dragging = ref(false)
const confirmedRestore = ref('')
const operations = ref<BackupOperation[]>([])
const busy = ref(false)
const error = ref('')
let poll: ReturnType<typeof setTimeout> | undefined
let disposed = false

async function load() {
  clearTimeout(poll)
  try {
    const result = await backups.restores()
    if (disposed) return
    operations.value = result
    const completed = result.find((operation) => operation.id === confirmedRestore.value && operation.state === 'completed')
    if (completed?.company) {
      confirmedRestore.value = ''
      await router.push({ name: 'staff-home', params: { company: completed.company.slug } })
      return
    }
    if (result.some(({ state }) => state === 'pending' || state === 'running')) {
      poll = setTimeout(() => void load(), 2_000)
    }
  } catch (cause) {
    showError(cause)
  }
}

function choose(event: Event) {
  file.value = (event.target as HTMLInputElement).files?.[0]
}

function onDrop(event: DragEvent) {
  dragging.value = false
  const dropped = event.dataTransfer?.files?.[0]
  if (dropped) {
    file.value = dropped
  }
}

function stateTone(state: string): 'positive' | 'danger' | 'warning' | 'info' | 'neutral' {
  if (state === 'completed') return 'positive'
  if (state === 'failed') return 'danger'
  if (state === 'preview') return 'info'
  if (state === 'pending' || state === 'running') return 'warning'
  return 'neutral'
}

function showError(cause: unknown) {
  error.value = cause instanceof Error ? cause.message : 'The restore request failed.'
}

async function run(operation: () => Promise<unknown>) {
  busy.value = true
  error.value = ''
  try {
    await operation()
    await load()
  } catch (cause) {
    showError(cause)
  } finally {
    busy.value = false
  }
}

async function confirm(id: string) {
  await backups.confirm(id)
  confirmedRestore.value = id
}

async function submit() {
  if (file.value) {
    await backups.stage(file.value)
    file.value = undefined
  }
}

onMounted(() => void load())
onUnmounted(() => { disposed = true; clearTimeout(poll) })
</script>

<template>
  <OnboardingLayout>
    <div class="mx-auto max-w-3xl space-y-5">
      <h1 class="text-2xl font-semibold">Restore from backup</h1>
      <p class="text-sm text-muted-foreground">Upload a signed PocketBase company backup to create a new company. You will be its owner.</p>
      <Notice v-if="error" kind="error" :message="error" />
      <form class="ui-card space-y-4 bg-card p-6" @submit.prevent="run(submit)">
        <label
          class="flex cursor-pointer flex-col items-center gap-2 rounded-lg border-2 border-dashed p-6 text-center text-sm transition"
          :class="dragging ? 'border-primary bg-muted/50' : 'border-border hover:bg-muted/30'"
          data-testid="restore-dropzone"
          @dragover.prevent="dragging = true"
          @dragleave.prevent="dragging = false"
          @drop.prevent="onDrop"
        >
          <UiIcon name="arrow-up-tray" class="size-6 text-muted-foreground" />
          <span class="font-medium">{{ file ? file.name : 'Drop a backup ZIP here, or click to choose a file' }}</span>
          <span class="text-xs text-muted-foreground">Signed PocketBase company backup (.zip)</span>
          <input type="file" accept=".zip,application/zip" class="sr-only" @change="choose" />
        </label>
        <div class="flex justify-end">
          <button type="submit" class="ui-button ui-button-primary" :disabled="busy || !file">Inspect bundle</button>
        </div>
      </form>
      <ul v-if="operations.length" class="divide-y divide-border rounded-lg border border-border bg-card">
        <li v-for="record in operations" :key="record.id" class="space-y-2 p-4 text-sm">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2 class="font-medium">{{ record.preview?.name || 'Company backup' }}</h2>
            <UiBadge role="status" :tone="stateTone(record.state)" class="capitalize">{{ record.state }}</UiBadge>
          </div>
          <p v-if="record.state === 'preview' && record.preview" class="text-muted-foreground">
            {{ record.preview.matched_users }} of {{ record.preview.referenced_users }} historical users match by email.
            Existing accounts matched by email retain their company roles. Unmatched activity will be attributed to you.
          </p>
          <p v-if="record.error" class="text-destructive">{{ record.error }}</p>
          <div class="flex flex-wrap gap-2 pt-1">
            <button v-if="record.state === 'preview'" type="button" class="ui-button ui-button-primary ui-button-sm" :disabled="busy"
              @click="run(() => confirm(record.id))">Restore as a new company</button>
            <button v-if="record.state !== 'completed'" type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="busy"
              @click="run(() => backups.cancel(record.id))">Cancel</button>
            <RouterLink v-if="record.company" class="ui-button ui-button-primary ui-button-sm"
              :to="{ name: 'staff-home', params: { company: record.company.slug } }">Open {{ record.company.name }}</RouterLink>
          </div>
        </li>
      </ul>
    </div>
  </OnboardingLayout>
</template>
