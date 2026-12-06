<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { clientFor } from '@/auth/clients'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  createPortalApi,
  PortalApiError,
  type EmployeeInfo,
  type EmployeeInfoPayload,
  type PortalApi,
} from './api'

const props = defineProps<{
  slug: string
  api?: PortalApi
}>()

const { t } = useI18n()
const api = computed(() => props.api ?? createPortalApi('employee'))
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const notice = ref('')
const info = ref<EmployeeInfo | null>(null)
const form = ref<EmployeeInfoPayload>({
  billing_line1: '',
  billing_line2: '',
  billing_city: '',
  billing_region: '',
  billing_postal_code: '',
  billing_country: 'US',
  version: '',
})
const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const savingPassword = ref(false)
const passwordError = ref('')
const passwordNotice = ref('')
const passwordFieldErrors = ref<Record<string, string>>({})
let generation = 0

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  notice.value = ''
  try {
    const result = await api.value.employeeInfo(props.slug)
    if (current === generation) {
      info.value = result
      form.value = {
        billing_line1: result.billing_line1,
        billing_line2: result.billing_line2,
        billing_city: result.billing_city,
        billing_region: result.billing_region,
        billing_postal_code: result.billing_postal_code,
        billing_country: result.billing_country || 'US',
        version: result.version,
      }
    }
  } catch {
    if (current === generation) {
      error.value = t('portalSelfServiceError')
    }
  } finally {
    if (current === generation) {
      loading.value = false
    }
  }
}

async function save(): Promise<void> {
  saving.value = true
  error.value = ''
  notice.value = ''
  try {
    const result = await api.value.updateEmployeeInfo(props.slug, form.value)
    info.value = result
    form.value.version = result.version
    notice.value = t('employeeInfoSaved')
  } catch (err) {
    error.value = err instanceof PortalApiError && err.message && err.message !== 'network'
      ? err.message
      : t('employeeInfoSaveError')
  } finally {
    saving.value = false
  }
}

async function savePassword(): Promise<void> {
  savingPassword.value = true
  passwordError.value = ''
  passwordNotice.value = ''
  passwordFieldErrors.value = {}
  try {
    const result = await api.value.setEmployeePassword(props.slug, {
      current_password: currentPassword.value,
      password: newPassword.value,
      password_confirmation: confirmPassword.value,
    })
    if (result.token) {
      clientFor('employee').authStore.save(result.token)
    }
    if (info.value) {
      info.value = { ...info.value, has_password: result.has_password }
    }
    currentPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
    passwordNotice.value = t('employeePasswordSaved')
  } catch (err) {
    const fields = passwordFieldMessages(err)
    passwordFieldErrors.value = fields
    if (Object.keys(fields).length === 0) {
      passwordError.value = err instanceof PortalApiError && err.message && err.message !== 'network'
        ? err.message
        : t('employeePasswordSaveError')
    }
  } finally {
    savingPassword.value = false
  }
}

function passwordFieldMessages(err: unknown): Record<string, string> {
  if (!(err instanceof PortalApiError) || !err.payload || typeof err.payload !== 'object') {
    return {}
  }
  const errors = (err.payload as { errors?: unknown }).errors
  if (!errors || typeof errors !== 'object') {
    return {}
  }
  const result: Record<string, string> = {}
  for (const field of ['current_password', 'password']) {
    const list = (errors as Record<string, unknown>)[field]
    if (Array.isArray(list) && typeof list[0] === 'string') {
      result[field] = list[0]
    }
  }
  return result
}

onMounted(load)
watch(() => props.slug, load)
</script>

<template>
  <section class="flex flex-col gap-6" data-testid="employee-info-view">
    <div class="flex flex-wrap items-end justify-between gap-4">
      <h1 class="text-2xl font-semibold">{{ t('employeeInfoHeading') }}</h1>
      <RouterLink
        class="ui-button ui-button-ghost ui-button-sm"
        :to="{ name: 'employee-home', params: { company: slug } }"
      ><UiIcon name="arrow-left" />{{ t('portalBackToDashboard') }}</RouterLink>
    </div>

    <p v-if="loading" class="text-sm text-muted-foreground">{{ t('portalSelfServiceLoading') }}</p>
    <p v-else-if="error && !info" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert">
      {{ error }}
    </p>
    <form v-else-if="info" class="flex max-w-2xl flex-col gap-5" @submit.prevent="save">
      <div class="ui-card p-5 text-sm">
        <div class="flex justify-between gap-4"><span class="text-muted-foreground">{{ t('name') }}</span><span class="font-medium">{{ info.name }}</span></div>
        <div class="mt-1.5 flex justify-between gap-4"><span class="text-muted-foreground">{{ t('email') }}</span><span>{{ info.email }}</span></div>
        <div v-if="info.employee_no" class="mt-1.5 flex justify-between gap-4"><span class="text-muted-foreground">{{ t('employeeNumber') }}</span><span class="font-mono">{{ info.employee_no }}</span></div>
        <div v-if="info.job_title" class="mt-1.5 flex justify-between gap-4"><span class="text-muted-foreground">{{ t('jobTitle') }}</span><span>{{ info.job_title }}</span></div>
      </div>

      <div class="ui-card p-5">
        <h2 class="text-lg font-semibold">{{ t('employeeMailingAddress') }}</h2>
        <div class="mt-3 grid gap-3 sm:grid-cols-2">
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeAddressLine1') }}</span>
            <input v-model="form.billing_line1" class="ui-field" maxlength="255" data-testid="employee-info-line1" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeAddressLine2') }}</span>
            <input v-model="form.billing_line2" class="ui-field" maxlength="255" data-testid="employee-info-line2" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeCity') }}</span>
            <input v-model="form.billing_city" class="ui-field" maxlength="120" data-testid="employee-info-city" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeRegion') }}</span>
            <input v-model="form.billing_region" class="ui-field" maxlength="120" data-testid="employee-info-region" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeePostalCode') }}</span>
            <input v-model="form.billing_postal_code" class="ui-field" maxlength="20" data-testid="employee-info-postal" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeCountry') }}</span>
            <input v-model="form.billing_country" class="ui-field" maxlength="2" data-testid="employee-info-country" />
          </label>
        </div>
      </div>

      <p v-if="error" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert" data-testid="employee-info-error">{{ error }}</p>
      <p v-if="notice" class="rounded-md border border-border bg-card px-3 py-2 text-sm" role="status" data-testid="employee-info-saved">{{ notice }}</p>
      <div class="flex justify-end">
        <button class="ui-button ui-button-primary" type="submit" :disabled="saving" data-testid="employee-info-save">
          {{ saving ? t('working') : t('employeeSaveChanges') }}
        </button>
      </div>
    </form>

    <form v-if="info" class="flex max-w-2xl flex-col gap-5" data-testid="employee-password-form" @submit.prevent="savePassword">
      <div class="ui-card p-5">
        <h2 class="text-lg font-semibold">{{ t('employeeAccountSecurity') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">
          {{ info.has_password ? t('employeePasswordChangeIntro') : t('employeePasswordSetIntro') }}
        </p>
        <div class="mt-3 flex flex-col gap-3">
          <label v-if="info.has_password" class="grid gap-1 text-sm font-medium">
            <span>{{ t('employeeCurrentPassword') }}</span>
            <input v-model="currentPassword" class="ui-field" type="password" autocomplete="current-password" data-testid="employee-password-current" />
            <span v-if="passwordFieldErrors.current_password" class="mt-1 block text-xs font-normal text-destructive" role="alert">{{ passwordFieldErrors.current_password }}</span>
          </label>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('employeeNewPassword') }}</span>
              <input v-model="newPassword" class="ui-field" type="password" autocomplete="new-password" data-testid="employee-password-new" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('employeeConfirmNewPassword') }}</span>
              <input v-model="confirmPassword" class="ui-field" type="password" autocomplete="new-password" data-testid="employee-password-confirmation" />
            </label>
          </div>
          <span v-if="passwordFieldErrors.password" class="text-xs text-destructive" role="alert">{{ passwordFieldErrors.password }}</span>
          <p v-if="passwordError" class="rounded-md border border-destructive bg-danger-bg px-3 py-2 text-sm" role="alert" data-testid="employee-password-error">{{ passwordError }}</p>
          <p v-if="passwordNotice" class="rounded-md border border-border bg-card px-3 py-2 text-sm" role="status" data-testid="employee-password-saved">{{ passwordNotice }}</p>
          <div class="flex justify-end">
            <button class="ui-button ui-button-primary" type="submit" :disabled="savingPassword" data-testid="employee-password-save">
              {{ savingPassword ? t('working') : (info.has_password ? t('employeeChangePassword') : t('employeeSetPassword')) }}
            </button>
          </div>
        </div>
      </div>
    </form>
  </section>
</template>
