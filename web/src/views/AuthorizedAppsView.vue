<script setup lang="ts">
import { onMounted, ref } from 'vue'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { authorizedApps, revokeAuthorizedApp, scopeLabel, type AuthorizedApp } from '@/oauth/api'

const apps = ref<AuthorizedApp[]>([])
const loading = ref(true)
const error = ref('')
const confirmation = ref('')
const busy = ref('')

onMounted(async () => {
  try {
    apps.value = await authorizedApps()
  } catch {
    error.value = 'Authorized apps could not be loaded.'
  } finally {
    loading.value = false
  }
})

async function revoke(id: string): Promise<void> {
  if (busy.value) return
  error.value = ''
  busy.value = id
  try {
    await revokeAuthorizedApp(id)
    apps.value = apps.value.filter((app) => app.client_id !== id)
    confirmation.value = ''
  } catch {
    error.value = 'The app’s access could not be revoked.'
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <AppShell>
    <SettingsLayout>
      <div class="max-w-2xl">
        <h2 class="text-base font-semibold">Authorized apps</h2>
        <p class="mt-1 text-sm text-muted-foreground">Applications connected to your account.</p>
        <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading authorized apps…</p>
        <Notice v-if="error" class="mt-4" kind="error" :message="error" />
        <p v-if="!loading && !error && !apps.length" class="mt-4 text-sm text-muted-foreground">You have no active app connections.</p>
        <ul v-if="apps.length" class="ui-card mt-5 divide-y divide-border bg-card">
          <li v-for="app in apps" :key="app.client_id" class="flex flex-wrap items-start justify-between gap-4 p-4">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="font-medium">{{ app.name }}</h3>
                <UiBadge>{{ app.sessions }} {{ app.sessions === 1 ? 'connection' : 'connections' }}</UiBadge>
              </div>
              <p class="mt-1 text-sm text-muted-foreground">{{ app.companies.join(', ') }}</p>
              <p class="mt-1 text-sm">{{ app.scopes.map(scopeLabel).join(', ') }}</p>
            </div>
            <button v-if="confirmation !== app.client_id" class="ui-button ui-button-outline ui-button-sm" type="button" :disabled="!!busy" @click="confirmation = app.client_id">Revoke access</button>
            <div v-else class="flex flex-wrap gap-2">
              <button class="ui-button ui-button-ghost ui-button-sm" type="button" :disabled="!!busy" @click="confirmation = ''">Cancel</button>
              <button class="ui-button ui-button-danger ui-button-sm" type="button" :disabled="!!busy" @click="revoke(app.client_id)">Confirm revoke</button>
            </div>
          </li>
        </ul>
      </div>
    </SettingsLayout>
  </AppShell>
</template>
