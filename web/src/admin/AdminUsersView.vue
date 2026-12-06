<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type AdminUser } from '@/admin/api'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import { formatShortUSDate } from '@/format'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const router = useRouter()

const users = ref<AdminUser[]>([])
const total = ref(0)
const page = ref(1)
const perPage = ref(25)
const q = ref('')
const status = ref('')
const loading = ref(true)
const error = ref('')
const notice = ref('')
const disableReason = ref('')
const editing = ref<AdminUser | null>(null)
const form = reactive({ name: '', email: '' })

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const result = await api.users({ q: q.value, status: status.value, page: page.value })
    users.value = result.users
    total.value = result.total
    perPage.value = result.per_page
  } catch (err) {
    if (await redirectStepUp(err)) return
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function redirectStepUp(err: unknown): Promise<boolean> {
  if (isStepUpRequired(err)) {
    await router.replace({ name: 'admin-confirm-password', query: { from: '/admin/users' } })
    return true
  }
  return false
}

async function apply(): Promise<void> {
  page.value = 1
  await load()
}

async function act(action: () => Promise<unknown>, message: string): Promise<void> {
  error.value = ''
  notice.value = ''
  try {
    await action()
    notice.value = message
    await load()
  } catch (err) {
    if (await redirectStepUp(err)) return
    error.value = adminMessage(err)
  }
}

function openEdit(user: AdminUser): void {
  editing.value = user
  form.name = user.name
  form.email = user.email
}

function closeEdit(): void {
  editing.value = null
}

async function saveEdit(): Promise<void> {
  if (!editing.value) return
  const target = editing.value
  await act(() => api.updateUser(target.id, { name: form.name, email: form.email }), t('adminUserSaved'))
  editing.value = null
}

async function disable(user: AdminUser): Promise<void> {
  await act(() => api.disableUser(user.id, disableReason.value), t('adminUserDisabled'))
  disableReason.value = ''
}
</script>

<template>
  <AdminLayout>
    <h2 class="text-base font-semibold">{{ t('adminUsers') }}</h2>
    <p class="mt-1 text-sm text-muted-foreground">{{ t('adminUsersIntro') }}</p>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="notice" class="mt-4" kind="status" :message="notice" />

    <div class="mt-4 flex flex-wrap items-end gap-3">
      <label class="text-sm sm:min-w-[260px]">
        <span class="sr-only">{{ t('searchLabel') }}</span>
        <input v-model="q" type="search" :placeholder="t('adminUserSearch')" data-testid="user-search"
          class="ui-field" @change="apply" />
      </label>
      <select v-model="status" class="ui-field w-auto min-w-[140px]" data-testid="user-status" @change="apply">
        <option value="">{{ t('adminAll') }}</option>
        <option value="active">{{ t('adminActive') }}</option>
        <option value="disabled">{{ t('adminDisabled') }}</option>
      </select>
    </div>

    <div class="mt-3 max-w-md">
      <label class="grid gap-1 text-sm font-medium">
        <span>{{ t('adminDisableReason') }}</span>
        <input v-model="disableReason" placeholder="e.g. Abuse report, compromised account, customer request" class="ui-field" data-testid="disable-reason" />
      </label>
    </div>

    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <div v-else class="mt-4 overflow-x-auto rounded-lg border border-border bg-card md:overflow-visible">
      <table class="ui-table w-full text-sm">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 text-left font-medium">{{ t('adminName') }}</th>
            <th class="px-4 py-2 text-left font-medium">{{ t('email') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('adminStatus') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">2FA</th>
            <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('adminCompanies') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">Joined</th>
            <th class="relative px-4 py-2 text-right"><span class="sr-only">{{ t('adminActions') }}</span></th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="user in users" :key="user.id" data-testid="user-row" :class="user.disabled_at ? 'opacity-60' : ''">
            <td class="px-4 py-2 font-medium">{{ user.name }}</td>
            <td class="px-4 py-2 text-muted-foreground">
              <span>{{ user.email }}</span>
              <UiBadge v-if="!user.verified" tone="warning" class="ml-1.5">{{ t('adminUnverified') }}</UiBadge>
            </td>
            <td class="whitespace-nowrap px-4 py-2">
              <div class="flex flex-wrap items-center gap-1">
                <UiBadge :tone="user.disabled_at ? 'danger' : 'positive'">
                  {{ user.disabled_at ? t('adminDisabled') : t('adminActive') }}
                </UiBadge>
                <UiBadge v-if="user.site_admin" tone="purple">{{ t('adminSiteAdmin') }}</UiBadge>
              </div>
              <span v-if="user.disabled_by" class="mt-1 block text-xs text-muted-foreground">{{ user.disabled_by }}<template v-if="user.disabled_reason"> — {{ user.disabled_reason }}</template></span>
            </td>
            <td class="whitespace-nowrap px-4 py-2">
              <UiBadge :tone="user.two_factor ? 'positive' : 'neutral'">{{ user.two_factor ? 'On' : 'Off' }}</UiBadge>
            </td>
            <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ user.companies }}</td>
            <td class="whitespace-nowrap px-4 py-2 text-muted-foreground">{{ formatShortUSDate(user.created) }}</td>
            <td class="whitespace-nowrap px-4 py-2 text-right">
              <UiRowActions :label="`Actions for ${user.name}`" testid="user-actions">
                <button type="button" class="ui-menu-item" data-testid="user-edit" @click="openEdit(user)">
                  <UiIcon name="pencil" /> {{ t('adminEdit') }}
                </button>
                <button v-if="!user.verified" type="button" class="ui-menu-item"
                  @click="act(() => api.verifyEmail(user.id), t('adminEmailVerified'))">
                  <UiIcon name="check" /> {{ t('adminMarkVerified') }}
                </button>
                <button v-if="!user.verified" type="button" class="ui-menu-item"
                  @click="act(() => api.resendVerification(user.id), t('adminVerificationSent'))">
                  <UiIcon name="envelope" /> {{ t('adminResendVerification') }}
                </button>
                <button type="button" class="ui-menu-item"
                  @click="act(() => api.sendPasswordReset(user.id), t('adminResetSent'))">
                  <UiIcon name="envelope" /> {{ t('adminSendReset') }}
                </button>
                <button type="button" class="ui-menu-item"
                  @click="act(() => api.resetTwoFactor(user.id), t('adminTwoFactorReset'))">
                  <UiIcon name="shield-check" /> {{ t('adminResetTwoFactor') }}
                </button>
                <hr class="my-1 border-border" />
                <button v-if="!user.site_admin" type="button" class="ui-menu-item" data-testid="make-admin"
                  @click="act(() => api.toggleSiteAdmin(user.id, true), t('adminAdminGranted'))">
                  <UiIcon name="shield-check" /> {{ t('adminMakeAdmin') }}
                </button>
                <button v-else type="button" class="ui-menu-item" data-testid="revoke-admin"
                  @click="act(() => api.toggleSiteAdmin(user.id, false), t('adminAdminRevoked'))">
                  <UiIcon name="shield-check" /> {{ t('adminRevokeAdmin') }}
                </button>
                <button v-if="!user.disabled_at" type="button" class="ui-menu-item text-destructive"
                  data-testid="disable-user" @click="disable(user)">
                  <UiIcon name="x-mark" /> {{ t('adminDisableAccount') }}
                </button>
                <button v-else type="button" class="ui-menu-item" data-testid="enable-user"
                  @click="act(() => api.enableUser(user.id), t('adminUserEnabled'))">
                  <UiIcon name="check" /> {{ t('adminEnableAccount') }}
                </button>
              </UiRowActions>
            </td>
          </tr>
          <tr v-if="!users.length"><td colspan="7" class="px-4 py-8 text-center text-muted-foreground">{{ t('adminNoUsers') }}</td></tr>
        </tbody>
      </table>
    </div>
    <div class="mt-4 flex items-center gap-3 text-sm">
      <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page <= 1" @click="page--; load()">{{ t('back') }}</button>
      <span class="text-muted-foreground">{{ page }} / {{ Math.max(1, Math.ceil(total / perPage)) }}</span>
      <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page * perPage >= total" @click="page++; load()">{{ t('adminNext') }}</button>
    </div>

    <UiModal :open="Boolean(editing)" :label="t('adminEditUser')" class="max-w-lg" @close="closeEdit">
      <form v-if="editing" class="space-y-4 p-6" data-testid="user-form" @submit.prevent="saveEdit">
        <h2 class="text-lg font-semibold">{{ t('adminEditUser') }}</h2>
        <label class="grid gap-1 text-sm font-medium">{{ t('name') }}
          <input v-model="form.name" required autofocus class="ui-field" data-testid="user-name" />
        </label>
        <label class="grid gap-1 text-sm font-medium">{{ t('email') }}
          <input v-model="form.email" type="email" required class="ui-field" data-testid="user-email" />
        </label>
        <p class="text-xs text-muted-foreground">{{ t('adminEmailChangeHint') }}</p>
        <div class="flex justify-end gap-2 pt-2">
          <button type="button" class="ui-button ui-button-ghost" data-testid="user-cancel" @click="closeEdit">{{ t('cancel') }}</button>
          <button type="submit" class="ui-button ui-button-primary" data-testid="user-save">{{ t('save') }}</button>
        </div>
      </form>
    </UiModal>
  </AdminLayout>
</template>
