<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type AdminCompanyDetail } from '@/admin/api'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { formatShortUSDate } from '@/format'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const detail = ref<AdminCompanyDetail | null>(null)
const loading = ref(true)
const error = ref('')
const notice = ref('')
const purgeName = ref('')
// What is running now, shown while a slow action works. Empty when idle.
const working = ref('')
const wipeOpen = ref(false)
const wipeStep = ref(1)
const wipeUnderstood = ref(false)
const wipeName = ref('')
const wipePhrase = ref('')
const wipeError = ref('')

const id = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const company = computed(() => detail.value?.company ?? null)

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    detail.value = await api.company(id.value)
  } catch (err) {
    if (isStepUpRequired(err)) {
      await router.replace({ name: 'admin-confirm-password', query: { from: route.fullPath } })
      return
    }
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function act(action: () => Promise<unknown>, message: string, label: string): Promise<void> {
  if (working.value) return
  error.value = ''
  notice.value = ''
  working.value = label
  try {
    await action()
    notice.value = message
    await load()
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    working.value = ''
  }
}

async function purge(): Promise<void> {
  if (!company.value || working.value) return
  error.value = ''
  notice.value = ''
  working.value = t('adminPurging', { name: company.value.name })
  try {
    await api.purgeCompany(company.value.id, purgeName.value)
    await router.replace({ name: 'admin-companies' })
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    working.value = ''
  }
}

function resetWipe(): void {
  wipeStep.value = 1
  wipeUnderstood.value = false
  wipeName.value = ''
  wipePhrase.value = ''
  wipeError.value = ''
}

function openWipe(): void {
  resetWipe()
  wipeOpen.value = true
}

function closeWipe(): void {
  if (!working.value) wipeOpen.value = false
}

async function wipe(): Promise<void> {
  const target = company.value
  if (!target || working.value || wipeName.value !== target.name || wipePhrase.value !== 'WIPE') return
  error.value = ''
  notice.value = ''
  wipeError.value = ''
  working.value = t('adminWiping', { name: target.name })
  try {
    const result = await api.wipeCompany(target.id, wipeName.value, wipePhrase.value)
    wipeOpen.value = false
    notice.value = t(result.file_cleanup_pending ? 'adminWipedFileCleanupPending' : 'adminWiped', { name: target.name, rows: result.rows })
    await load()
  } catch (err) {
    if (isStepUpRequired(err)) {
      wipeOpen.value = false
      resetWipe()
      await router.replace({ name: 'admin-confirm-password', query: { from: route.fullPath } })
      return
    }
    wipeError.value = adminMessage(err)
  } finally {
    working.value = ''
  }
}
</script>

<template>
  <AdminLayout>
    <RouterLink :to="{ name: 'admin-companies' }" class="ui-button ui-button-ghost ui-button-sm">
      <UiIcon name="chevron-left" /> {{ t('adminAllCompanies') }}
    </RouterLink>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="notice" class="mt-4" kind="status" :message="notice" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <div v-if="working && !wipeOpen" class="mt-4 flex items-start gap-3 rounded-lg border border-border bg-muted p-4 text-sm" role="status" aria-live="polite" data-testid="admin-working">
      <span class="mt-0.5 inline-block size-4 shrink-0 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" />
      <span><strong class="font-medium">{{ working }}</strong><br>{{ t('adminWorkingKeepOpen') }}</span>
    </div>

    <template v-if="company">
      <h2 class="mt-4 text-lg font-semibold">{{ company.name }}</h2>
      <p class="mt-1 text-sm text-muted-foreground">{{ t('adminCompanyIntro') }}</p>

      <div v-if="company.deleted_at" class="mt-4 rounded-lg border border-destructive/40 bg-danger-bg p-4 text-sm text-destructive" data-testid="company-deleted-banner">
        {{ t('adminCompanyDeletedBanner', { date: formatShortUSDate(company.deleted_at) }) }}
      </div>
      <div v-if="company.deleted_at && !company.owner" class="mt-4 rounded-lg border border-warning bg-warning-bg p-4 text-sm text-warning-foreground" data-testid="company-ownerless">
        {{ t('adminCompanyOwnerless') }}
      </div>

      <section class="ui-card mt-6 bg-card p-5">
        <h3 class="text-base font-semibold">{{ t('adminIdentity') }}</h3>
        <dl class="mt-3 grid grid-cols-1 gap-3 text-sm sm:grid-cols-2">
          <div><dt class="text-muted-foreground">{{ t('adminSlug') }}</dt><dd class="font-mono">{{ company.slug }}</dd></div>
          <div><dt class="text-muted-foreground">{{ t('adminOwner') }}</dt><dd>{{ company.owner || '—' }}</dd></div>
          <div><dt class="text-muted-foreground">{{ t('adminCreated') }}</dt><dd>{{ formatShortUSDate(company.created) }}</dd></div>
          <div><dt class="text-muted-foreground">{{ t('adminCountry') }}</dt><dd>{{ company.address_country || '—' }}</dd></div>
        </dl>
      </section>

      <section class="ui-card mt-6 bg-card p-5">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h3 class="text-base font-semibold">{{ t('adminPayrollAccess') }}</h3>
            <p class="mt-1 text-sm text-muted-foreground">{{ t('adminPayrollAccessIntro') }}</p>
            <p v-if="company.payroll_admin_enabled_at" class="mt-2 text-xs text-muted-foreground">
              {{ t('adminGrantedBy', { by: company.payroll_admin_enabled_by || '—' }) }}
            </p>
          </div>
          <button type="button" class="ui-button ui-button-outline" data-testid="payroll-override" :disabled="!!working"
            @click="act(() => api.payrollOverride(company!.id, !company!.payroll_admin_enabled_at), t('adminSaved'), t('adminSaving'))">
            {{ company.payroll_admin_enabled_at ? t('adminRemoveOverride') : t('adminGrantPayroll') }}
          </button>
        </div>
      </section>

      <section class="ui-card mt-6 border-destructive/40 bg-card p-5">
        <h3 class="text-base font-semibold">{{ t('adminDangerZone') }}</h3>
        <template v-if="company.deleted_at">
          <p class="mt-2 text-sm text-muted-foreground">{{ t('adminRestoreIntro') }}</p>
          <button type="button" class="ui-button ui-button-primary mt-3" data-testid="restore-company" :disabled="!!working"
            @click="act(() => api.restoreCompany(company!.id), t('adminCompanyRestored'), t('adminRestoring', { name: company!.name }))">{{ t('adminRestoreCompany') }}</button>
          <div class="mt-4 border-t border-border pt-4">
            <p class="text-sm text-muted-foreground">{{ t('adminPurgeIntro') }}</p>
            <input v-model="purgeName" class="ui-field mt-2 block max-w-sm" :placeholder="t('adminPurgeConfirm', { name: company.name })" data-testid="purge-name" />
            <button type="button" class="ui-button ui-button-danger mt-2" data-testid="purge-company"
              :disabled="!!working || purgeName !== company.name" @click="purge">{{ working ? t('working') : t('adminPurge') }}</button>
          </div>
        </template>
        <template v-else>
          <p class="mt-2 text-sm text-muted-foreground">{{ t('adminDeleteIntro') }}</p>
          <button type="button" class="ui-button ui-button-danger mt-3" data-testid="delete-company" :disabled="!!working"
            @click="act(() => api.deleteCompany(company!.id), t('adminCompanyDeleted'), t('adminDeleting', { name: company!.name }))">{{ t('adminMarkDeleted') }}</button>
          <div class="mt-4 border-t border-border pt-4">
            <h4 class="text-sm font-semibold">{{ t('adminWipeTitle') }}</h4>
            <p class="mt-1 text-sm text-muted-foreground">{{ t('adminWipeIntro') }}</p>
            <button type="button" class="ui-button ui-button-danger mt-3" data-testid="wipe-company" :disabled="!!working" @click="openWipe">
              {{ t('adminWipeStart') }}
            </button>
          </div>
        </template>
      </section>

      <UiModal :open="wipeOpen" :label="t('adminWipeTitle')" @close="closeWipe">
        <div class="max-w-xl space-y-4 p-5 text-sm" data-testid="wipe-dialog">
          <p class="text-xs font-medium uppercase tracking-wide text-muted-foreground">{{ t('adminWipeStep', { step: wipeStep, steps: 3 }) }}</p>
          <template v-if="wipeStep === 1">
            <h3 class="text-base font-semibold text-destructive">{{ t('adminWipeWarnTitle', { name: company.name }) }}</h3>
            <p>{{ t('adminWipeWarnDeleted') }}</p>
            <p>{{ t('adminWipeWarnKept') }}</p>
            <p class="font-medium">{{ t('adminWipeWarnBackup') }}</p>
            <label class="flex items-start gap-2">
              <input v-model="wipeUnderstood" type="checkbox" class="mt-0.5" data-testid="wipe-understood" />
              <span>{{ t('adminWipeUnderstood') }}</span>
            </label>
            <div class="flex flex-wrap justify-end gap-2">
              <button type="button" class="ui-button ui-button-outline" @click="closeWipe">{{ t('cancel') }}</button>
              <button type="button" class="ui-button ui-button-danger" data-testid="wipe-next" :disabled="!wipeUnderstood" @click="wipeStep = 2">{{ t('adminWipeContinue') }}</button>
            </div>
          </template>
          <template v-else-if="wipeStep === 2">
            <h3 class="text-base font-semibold text-destructive">{{ t('adminWipeNameTitle') }}</h3>
            <label class="block">
              <span>{{ t('adminPurgeConfirm', { name: company.name }) }}</span>
              <input v-model="wipeName" class="ui-field mt-2 block w-full" autocomplete="off" data-testid="wipe-name" />
            </label>
            <div class="flex flex-wrap justify-end gap-2">
              <button type="button" class="ui-button ui-button-outline" @click="wipeStep = 1">{{ t('adminWipeBack') }}</button>
              <button type="button" class="ui-button ui-button-danger" data-testid="wipe-next" :disabled="wipeName !== company.name" @click="wipeStep = 3">{{ t('adminWipeContinue') }}</button>
            </div>
          </template>
          <template v-else>
            <h3 class="text-base font-semibold text-destructive">{{ t('adminWipeFinalTitle') }}</h3>
            <p>{{ t('adminWipeFinal', { name: company.name }) }}</p>
            <label class="block">
              <span>{{ t('adminWipePhrase') }}</span>
              <input v-model="wipePhrase" class="ui-field mt-2 block w-full font-mono" autocomplete="off" :disabled="!!working" data-testid="wipe-phrase" />
            </label>
            <Notice v-if="wipeError" kind="error" :message="wipeError" />
            <div v-if="working" class="flex items-start gap-3 rounded-lg border border-border bg-muted p-3" role="status" aria-live="polite" data-testid="wipe-working">
              <span class="mt-0.5 inline-block size-4 shrink-0 animate-spin rounded-full border-2 border-current border-t-transparent" aria-hidden="true" />
              <span><strong class="font-medium">{{ working }}</strong><br>{{ t('adminWorkingKeepOpen') }}</span>
            </div>
            <div class="flex flex-wrap justify-end gap-2">
              <button type="button" class="ui-button ui-button-outline" :disabled="!!working" @click="wipeStep = 2">{{ t('adminWipeBack') }}</button>
              <button type="button" class="ui-button ui-button-danger" data-testid="wipe-confirm"
                :disabled="!!working || wipePhrase !== 'WIPE' || wipeName !== company.name" @click="wipe">
                {{ working ? t('working') : t('adminWipeConfirm') }}
              </button>
            </div>
          </template>
        </div>
      </UiModal>
    </template>
  </AdminLayout>
</template>
