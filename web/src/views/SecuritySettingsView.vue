<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { clientFor } from '@/auth/clients'
import {
  defaultPasskeyName,
  deletePasskey,
  listPasskeys,
  passkeysSupported,
  registerPasskey,
  type Passkey,
} from '@/auth/passkey'
import { logoutOtherDevices } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import {
  settingsApi,
  SettingsApiError,
  type SecurityInfo,
  type SettingsApi,
  type StaffSession,
} from '@/settings/api'

const props = defineProps<{ api?: SettingsApi }>()
const api = props.api ?? settingsApi
const { t } = useI18n()
const router = useRouter()

const security = ref<SecurityInfo | null>(null)
const loading = ref(true)
const loadError = ref('')
const saveError = ref('')
const saved = ref('')
const busy = ref(false)
const form = reactive({ currentPassword: '', password: '', confirmation: '' })
const logoutPassword = ref('')
const logoutError = ref('')
const logoutDone = ref(false)
const sessions = ref<StaffSession[]>([])
const sessionError = ref('')
const sessionStatus = ref('')
const revokingId = ref('')
const canUsePasskeys = passkeysSupported()
const passkeys = ref<Passkey[]>([])
const passkeyName = ref(defaultPasskeyName())
const passkeyError = ref('')
const passkeyStatus = ref('')
const passkeyBusy = ref(false)
const removingPasskey = ref('')

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    security.value = await api.getSecurity()
    sessions.value = await api.listSessions()
    void loadPasskeys()
  } catch (err) {
    if (err instanceof SettingsApiError && err.status === 403 && err.code === 'recent_auth_required') {
      await router.replace({ name: 'two-factor-reconfirm', query: { from: '/settings/security' } })
      return
    }
    loadError.value = t('settingsSecurityLoadFailed')
  } finally {
    loading.value = false
  }
}

async function loadPasskeys(): Promise<void> {
  try {
    passkeys.value = await listPasskeys(clientFor('staff'))
  } catch {
    passkeyError.value = t('passkeysLoadFailed')
  }
}

async function addPasskey(): Promise<void> {
  passkeyError.value = ''
  passkeyStatus.value = ''
  passkeyBusy.value = true
  try {
    await registerPasskey(clientFor('staff'), passkeyName.value || defaultPasskeyName())
    passkeyStatus.value = t('passkeysAdded')
    await loadPasskeys()
  } catch (err) {
    if (err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
      return
    }
    if (err && typeof err === 'object' && 'status' in err && (err as { status: number }).status === 403) {
      await router.replace({ name: 'two-factor-reconfirm', query: { from: '/settings/security' } })
      return
    }
    passkeyError.value = t('passkeyAddFailed')
  } finally {
    passkeyBusy.value = false
  }
}

async function removePasskey(passkey: Passkey): Promise<void> {
  passkeyError.value = ''
  passkeyStatus.value = ''
  removingPasskey.value = passkey.id
  try {
    await deletePasskey(clientFor('staff'), passkey.id)
    passkeys.value = passkeys.value.filter((row) => row.id !== passkey.id)
    passkeyStatus.value = t('passkeysRemoved')
  } catch {
    passkeyError.value = t('passkeysRemoveFailed')
  } finally {
    removingPasskey.value = ''
  }
}

async function revokeSession(session: StaffSession): Promise<void> {
  sessionError.value = ''
  sessionStatus.value = ''
  revokingId.value = session.id
  try {
    await api.revokeSession(session.id)
    sessions.value = sessions.value.filter((row) => row.id !== session.id)
    sessionStatus.value = t('settingsSessionsRevoked')
  } catch {
    sessionError.value = t('settingsSessionsFailed')
  } finally {
    revokingId.value = ''
  }
}

function sessionLabel(session: StaffSession): string {
  return session.user_agent || t('settingsSessionsUnknownDevice')
}

async function changePassword(): Promise<void> {
  busy.value = true
  saveError.value = ''
  saved.value = ''
  try {
    const token = await api.changePassword(form.currentPassword, form.password, form.confirmation)
    clientFor('staff').authStore.save(token, clientFor('staff').authStore.record)
    form.currentPassword = ''
    form.password = ''
    form.confirmation = ''
    saved.value = t('settingsPasswordChanged')
  } catch (err) {
    if (err instanceof SettingsApiError && err.status === 422) {
      saveError.value = Object.values(err.fields)[0]?.[0] ?? t('settingsPasswordInvalid')
    } else {
      saveError.value = t('settingsPasswordFailed')
    }
  } finally {
    busy.value = false
  }
}

async function signOutOthers(): Promise<void> {
  logoutError.value = ''
  logoutDone.value = false
  busy.value = true
  const result = await logoutOtherDevices(clientFor('staff'), logoutPassword.value)
  busy.value = false
  if (!result.ok) {
    logoutError.value = result.failure.status === 422 ? t('logoutOthersPasswordIncorrect') : t('settingsSaveFailed')
    return
  }
  logoutPassword.value = ''
  logoutDone.value = true
}
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <h2 class="text-base font-semibold">{{ t('settingsSecurity') }}</h2>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('settingsSecurityIntro') }}</p>

    <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <template v-if="!loading && security">
      <section class="mt-8 max-w-lg border-t border-border pt-6" data-testid="password-section">
        <h2 class="text-lg font-semibold">{{ t('settingsUpdatePassword') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsUpdatePasswordHint') }}</p>
        <Notice v-if="saveError" class="mt-3" kind="error" :message="saveError" />
        <Notice v-if="saved" class="mt-3" kind="status" :message="saved" />
        <form class="mt-4 flex flex-col gap-3" data-testid="password-form" @submit.prevent="changePassword">
          <label class="block text-sm">
            {{ t('settingsCurrentPassword') }}
            <input v-model="form.currentPassword" type="password" autocomplete="current-password" required data-testid="current-password" class="ui-field mt-1 block" />
          </label>
          <label class="block text-sm">
            {{ t('settingsNewPassword') }}
            <input v-model="form.password" type="password" autocomplete="new-password" required data-testid="new-password" class="ui-field mt-1 block" />
          </label>
          <label class="block text-sm">
            {{ t('settingsConfirmPassword') }}
            <input v-model="form.confirmation" type="password" autocomplete="new-password" required data-testid="confirm-password" class="ui-field mt-1 block" />
          </label>
          <p class="text-xs text-muted-foreground">{{ security.password_policy }}</p>
          <button type="submit" class="self-start ui-button ui-button-primary" data-testid="password-save" :disabled="busy">
            {{ busy ? t('working') : t('save') }}
          </button>
        </form>
      </section>

      <section class="mt-10 max-w-lg border-t border-border pt-6" data-testid="two-factor-section">
        <h2 class="text-lg font-semibold">{{ t('settingsTwoFactor') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsTwoFactorNative') }}</p>
        <p class="mt-2 text-sm">{{ security.two_factor.confirmed ? t('settingsTwoFactorConfirmed') : t('settingsTwoFactorPending') }}</p>
      </section>

      <section class="mt-10 max-w-lg border-t border-border pt-6" data-testid="passkeys-section">
        <h2 class="text-lg font-semibold">{{ t('passkeysTitle') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('passkeysIntro') }}</p>
        <Notice v-if="passkeyError" class="mt-3" kind="error" :message="passkeyError" />
        <Notice v-if="passkeyStatus" class="mt-3" kind="status" :message="passkeyStatus" />
        <ul v-if="passkeys.length > 0" class="mt-4 divide-y divide-border rounded-md border border-border" data-testid="passkey-list">
          <li v-for="passkey in passkeys" :key="passkey.id" class="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-sm">
            <div>
              <p class="font-medium">{{ passkey.name || t('passkeysTitle') }}</p>
              <p class="text-xs text-muted-foreground">
                {{ t('passkeysCreated', { when: passkey.created }) }}
                <span v-if="passkey.lastUsed"> · {{ t('passkeysLastUsed', { when: passkey.lastUsed }) }}</span>
              </p>
            </div>
            <button
              type="button"
              class="ui-button ui-button-outline ui-button-sm"
              data-testid="passkey-remove"
              :disabled="removingPasskey === passkey.id"
              @click="removePasskey(passkey)"
            >
              {{ t('passkeysRemove') }}
            </button>
          </li>
        </ul>
        <p v-else class="mt-3 text-sm text-muted-foreground" data-testid="passkey-empty">{{ t('passkeysEmpty') }}</p>
        <form v-if="canUsePasskeys" class="mt-4 flex flex-col gap-3" data-testid="passkey-add-form" @submit.prevent="addPasskey">
          <label class="block text-sm">
            {{ t('passkeyName') }}
            <input v-model="passkeyName" type="text" maxlength="255" data-testid="passkey-name" class="ui-field mt-1 block" />
          </label>
          <button type="submit" class="self-start ui-button ui-button-outline" data-testid="passkey-add" :disabled="passkeyBusy">
            {{ passkeyBusy ? t('working') : t('passkeysAdd') }}
          </button>
        </form>
        <p v-else class="mt-3 text-sm text-muted-foreground">{{ t('passkeysUnsupported') }}</p>
      </section>

      <section class="mt-10 max-w-lg border-t border-border pt-6" data-testid="sessions-section">
        <h2 class="text-lg font-semibold">{{ t('settingsBrowserSessions') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsBrowserSessionsHint') }}</p>
        <Notice v-if="sessionError" class="mt-3" kind="error" :message="sessionError" />
        <Notice v-if="sessionStatus" class="mt-3" kind="status" :message="sessionStatus" />
        <ul v-if="sessions.length > 0" class="mt-4 divide-y divide-border rounded-md border border-border" data-testid="session-list">
          <li v-for="session in sessions" :key="session.id" class="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-sm">
            <div>
              <p class="font-medium">{{ sessionLabel(session) }}</p>
              <p class="text-xs text-muted-foreground">
                {{ session.ip }}
                <span v-if="session.last_seen"> · {{ t('settingsSessionsLastSeen', { when: session.last_seen }) }}</span>
              </p>
            </div>
            <UiBadge v-if="session.current" tone="positive">{{ t('settingsSessionsCurrent') }}</UiBadge>
            <button
              v-else
              type="button"
              class="ui-button ui-button-outline ui-button-sm"
              data-testid="session-revoke"
              :disabled="revokingId === session.id"
              @click="revokeSession(session)"
            >
              {{ revokingId === session.id ? t('settingsSessionsRevoking') : t('settingsSessionsRevoke') }}
            </button>
          </li>
        </ul>
        <p v-else class="mt-3 text-sm text-muted-foreground" data-testid="session-empty">{{ t('settingsSessionsEmpty') }}</p>
        <Notice v-if="logoutError" class="mt-3" kind="error" :message="logoutError" />
        <Notice v-if="logoutDone" class="mt-3" kind="status" :message="t('logoutOthersDone')" />
        <form class="mt-4 flex flex-col gap-3" data-testid="logout-others-form" @submit.prevent="signOutOthers">
          <label class="block text-sm">
            {{ t('logoutOthersPassword') }}
            <input v-model="logoutPassword" type="password" autocomplete="current-password" required data-testid="logout-others-password" class="ui-field mt-1 block" />
          </label>
          <button type="submit" class="self-start ui-button ui-button-outline" data-testid="logout-others-submit" :disabled="busy">
            {{ busy ? t('working') : t('logoutOthersSubmit') }}
          </button>
        </form>
      </section>

      <section class="mt-10 max-w-lg border-t border-border pt-6">
        <h2 class="text-lg font-semibold">{{ t('settingsAuthorizedApps') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsAuthorizedAppsHint') }}</p>
        <RouterLink :to="{ name: 'authorized-apps' }" class="mt-3 inline-block text-sm text-primary underline">
          {{ t('settingsAuthorizedAppsManage') }}
        </RouterLink>
      </section>
    </template>
    </SettingsLayout>
  </AppShell>
</template>
