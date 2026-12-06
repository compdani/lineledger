<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { clientFor } from '@/auth/clients'
import { validateSession } from '@/auth/session'
import { tokenAcceptable } from '@/auth/session-store'
import AuthLayout from '@/components/AuthLayout.vue'
import TurnstileWidget from '@/components/TurnstileWidget.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { formatShortUSDate } from '@/format'
import {
  invitationApi,
  InvitationApiError,
  type InvitationApi,
  type InvitationPreview,
} from '@/companies/invitation'

const props = defineProps<{
  api?: InvitationApi
}>()

const api = props.api ?? invitationApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const token = computed(() => (typeof route.params.token === 'string' ? route.params.token : ''))

const preview = ref<InvitationPreview | null>(null)
const loading = ref(true)
const loadError = ref('')
const actionError = ref('')
const actionStatus = ref('')
const submitting = ref(false)
const signedInEmail = ref('')
const fieldErrors = ref<Record<string, string[]>>({})
const registered = ref(false)
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileWidget> | null>(null)

const form = reactive({
  name: '',
  email: '',
  password: '',
  passwordConfirm: '',
  terms: false,
})

const canRegister = computed(
  () => preview.value?.status === 'pending' && preview.value.registration_open && !signedInEmail.value,
)

onMounted(() => {
  void load()
})

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  await detectSession()
  if (!token.value) {
    loadError.value = t('invitationInvalid')
    loading.value = false
    return
  }
  try {
    preview.value = await api.preview(token.value)
    form.email = preview.value.email
  } catch (err) {
    loadError.value = err instanceof InvitationApiError && err.status === 404 ? t('invitationInvalid') : t('unexpected')
  } finally {
    loading.value = false
  }
}

async function detectSession(): Promise<void> {
  const client = clientFor('staff')
  if (!tokenAcceptable(client.authStore.token)) {
    return
  }
  try {
    const me = await validateSession('staff')
    signedInEmail.value = me.email
  } catch {
    signedInEmail.value = ''
  }
}

async function accept(): Promise<void> {
  actionError.value = ''
  actionStatus.value = ''
  submitting.value = true
  try {
    const accepted = await api.accept(token.value)
    await router.replace(accepted.next || `/${accepted.company_slug}/dashboard`)
  } catch (err) {
    actionError.value = invitationErrorText(err)
  } finally {
    submitting.value = false
  }
}

function fieldError(field: string): string {
  return fieldErrors.value[field]?.[0] ?? ''
}

async function register(): Promise<void> {
  actionError.value = ''
  actionStatus.value = ''
  fieldErrors.value = {}
  submitting.value = true
  try {
    await api.register(token.value, {
      name: form.name,
      email: form.email,
      password: form.password,
      passwordConfirm: form.passwordConfirm,
      terms: form.terms,
      ...(turnstileToken.value ? { turnstileToken: turnstileToken.value } : {}),
    })
    actionStatus.value = t('invitationRegistered')
    registered.value = true
    form.password = ''
    form.passwordConfirm = ''
    form.terms = false
  } catch (err) {
    turnstile.value?.reset()
    if (err instanceof InvitationApiError && err.status === 403) {
      actionError.value = t('registrationClosed')
    } else if (err instanceof InvitationApiError && err.status === 422) {
      fieldErrors.value = err.fields
      actionError.value = t('validation')
    } else {
      actionError.value = t('unexpected')
    }
  } finally {
    submitting.value = false
  }
}

function invitationErrorText(err: unknown): string {
  if (err instanceof InvitationApiError) {
    return err.message || t('unexpected')
  }
  return t('unexpected')
}
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-center text-xl font-semibold">{{ t('invitationTitle') }}</h1>
      <p v-if="loading" class="text-sm text-muted-foreground">{{ t('loading') }}</p>
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="actionError" kind="error" :message="actionError" />
      <Notice v-if="actionStatus" kind="status" :message="actionStatus" />

      <div v-if="preview" class="ui-card space-y-1 px-4 py-3 text-sm">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <p class="font-medium">{{ preview.company_name }}</p>
          <UiBadge tone="neutral" class="capitalize">{{ preview.role }}</UiBadge>
        </div>
        <p class="text-muted-foreground">{{ preview.email }}</p>
        <p v-if="preview.invited_by_name" class="text-xs text-muted-foreground">
          {{ t('invitationFrom', { name: preview.invited_by_name }) }}
        </p>
        <p class="text-xs text-muted-foreground">{{ t('invitationsExpires') }}: {{ formatShortUSDate(preview.expires_at) }}</p>
      </div>

      <template v-if="preview && preview.status === 'pending'">
        <template v-if="signedInEmail">
          <p class="text-sm">{{ t('invitationSignedInAs', { email: signedInEmail }) }}</p>
          <button
            type="button"
            class="ui-button ui-button-primary"
            data-testid="invitation-accept"
            :disabled="submitting"
            @click="accept"
          >
            {{ submitting ? t('working') : t('invitationAccept') }}
          </button>
        </template>

        <template v-else>
          <p class="text-sm">{{ t('invitationSignInFirst') }}</p>
          <RouterLink class="text-sm text-primary underline" :to="{ path: '/login' }">{{ t('signIn') }}</RouterLink>

          <form v-if="canRegister && !registered" class="mt-2 flex flex-col gap-3 border-t border-border pt-4" data-testid="invitation-register-form" @submit.prevent="register">
            <p class="text-sm font-medium">{{ t('invitationCreateAccount') }}</p>
            <label class="block text-sm">
              {{ t('name') }}
              <input v-model="form.name" required data-testid="invitation-name" class="ui-field mt-1 block" />
              <span v-if="fieldError('name')" class="mt-1 block text-sm text-destructive">{{ fieldError('name') }}</span>
            </label>
            <label class="block text-sm">
              {{ t('email') }}
              <input :value="form.email" readonly class="mt-1 block w-full rounded-md border border-border bg-muted px-3 py-2" />
            </label>
            <label class="block text-sm">
              {{ t('password') }}
              <input v-model="form.password" type="password" required data-testid="invitation-password" class="ui-field mt-1 block" />
              <span v-if="fieldError('password')" class="mt-1 block text-sm text-destructive">{{ fieldError('password') }}</span>
            </label>
            <label class="block text-sm">
              {{ t('confirmPassword') }}
              <input v-model="form.passwordConfirm" type="password" required data-testid="invitation-password-confirm" class="ui-field mt-1 block" />
            </label>
            <label class="flex items-start gap-3 text-sm">
              <input v-model="form.terms" type="checkbox" required data-testid="invitation-terms" />
              <span>
                {{ t('registrationTerms') }}
                <a class="text-primary underline" href="/terms.html" target="_blank" rel="noopener noreferrer">{{ t('legalTerms') }}</a>
                {{ t('and') }}
                <a class="text-primary underline" href="/privacy.html" target="_blank" rel="noopener noreferrer">{{ t('legalPrivacy') }}</a>
              </span>
            </label>
            <span v-if="fieldError('terms')" class="text-sm text-destructive">{{ fieldError('terms') }}</span>
            <TurnstileWidget ref="turnstile" action="register" @update:token="turnstileToken = $event" />
            <button type="submit" class="ui-button ui-button-primary" :disabled="submitting" data-testid="invitation-register">
              {{ submitting ? t('working') : t('invitationCreateAccount') }}
            </button>
          </form>
          <p v-else-if="!preview.registration_open" class="text-sm text-muted-foreground" data-testid="invitation-registration-closed">
            {{ t('registrationClosed') }}
          </p>
        </template>
      </template>

      <template v-else-if="preview">
        <Notice kind="error" :message="preview.status === 'expired' ? t('invitationExpired') : preview.status === 'accepted' ? t('invitationAlreadyAccepted') : t('invitationCancelled')" />
        <RouterLink class="text-sm text-primary underline" :to="{ path: '/login' }">{{ t('signIn') }}</RouterLink>
      </template>
    </div>
  </AuthLayout>
</template>
