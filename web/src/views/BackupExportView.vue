<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { BackupError, backups, type BackupOperation } from '@/backups/api'

const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.company ?? ''))
const rows = ref<BackupOperation[]>([])
const ready = ref(false)
const busy = ref(false)
const error = ref('')
let poll: ReturnType<typeof setTimeout> | undefined
let generation = 0

function stateTone(state: string): 'positive' | 'info' | 'danger' | 'neutral' {
  if (state === 'ready') return 'positive'
  if (state === 'pending' || state === 'running') return 'info'
  if (state === 'failed') return 'danger'
  return 'neutral'
}

function showError(cause: unknown) {
  if (cause instanceof BackupError && cause.code === 'recent_auth_required') {
    void router.replace({ name: 'two-factor-reconfirm', query: { from: route.fullPath } })
    return
  }
  error.value = cause instanceof Error ? cause.message : 'The backup request failed.'
}

async function load() {
  const current = generation
  clearTimeout(poll)
  try {
    const result = await backups.list(slug.value)
    if (current !== generation) return
    rows.value = result
    ready.value = true
    if (result.some(({ state }) => state === 'pending' || state === 'running')) {
      poll = setTimeout(() => void load(), 2_000)
    }
  } catch (cause) {
    if (current === generation) showError(cause)
  }
}

async function run(operation: () => Promise<unknown>, refresh = true) {
  busy.value = true
  error.value = ''
  try {
    await operation()
    if (refresh) await load()
  } catch (cause) {
    showError(cause)
  } finally {
    busy.value = false
  }
}

watch(slug, () => {
  generation++
  ready.value = false
  rows.value = []
  error.value = ''
  void load()
}, { immediate: true })
onUnmounted(() => { generation++; clearTimeout(poll) })
</script>

<template>
  <AppShell>
    <SettingsLayout>
      <div class="max-w-2xl">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 class="text-base font-semibold">Backup &amp; Export</h2>
            <p class="mt-1 text-sm text-muted-foreground">Company backups expire after seven days. Keep downloaded backups in a secure location.</p>
          </div>
          <button v-if="ready" type="button" class="ui-button ui-button-primary" :disabled="busy" @click="run(() => backups.create(slug))">
            <UiIcon name="archive-box" /> Create backup
          </button>
        </div>

        <Notice v-if="error" class="mt-4" kind="error" :message="error" />
        <p v-if="ready && rows.length === 0" class="ui-card mt-6 bg-card px-4 py-6 text-sm text-muted-foreground">No backups yet.</p>
        <ul v-else-if="rows.length" class="ui-card mt-6 divide-y divide-border bg-card">
          <li v-for="record in rows" :key="record.id" class="flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
            <div class="space-y-1">
              <div class="flex items-center gap-2">
                <UiBadge :tone="stateTone(record.state)" role="status" class="capitalize">{{ record.state }}</UiBadge>
                <span class="text-muted-foreground">{{ new Date(record.created.replace(' ', 'T')).toLocaleString() }}</span>
              </div>
              <p v-if="record.error" class="text-destructive">{{ record.error }}</p>
            </div>
            <div class="flex items-center gap-1">
              <button v-if="record.state === 'ready'" type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="busy"
                @click="run(() => backups.download(slug, record), false)">
                <UiIcon name="arrow-down-tray" /> Download
              </button>
              <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :disabled="busy" @click="run(() => backups.remove(slug, record.id))">
                <UiIcon name="trash" /> {{ record.state === 'pending' || record.state === 'running' ? 'Cancel' : 'Delete' }}
              </button>
            </div>
          </li>
        </ul>
      </div>
    </SettingsLayout>
  </AppShell>
</template>
