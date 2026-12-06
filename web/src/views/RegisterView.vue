<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { clientFor } from '@/auth/clients'
import {
  registerStaffAccount,
  type StaffRegistrationPayload,
  type StaffRegistrationResult,
} from '@/auth/registration'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import TurnstileWidget from '@/components/TurnstileWidget.vue'

const props = defineProps<{
  register?: (client: ReturnType<typeof clientFor>, payload: StaffRegistrationPayload) => Promise<StaffRegistrationResult>
}>()

const { t } = useI18n()
const submit = props.register ?? registerStaffAccount

const form = reactive({
  name: '',
  email: '',
  password: '',
  passwordConfirm: '',
  terms: false,
})
const saving = ref(false)
const done = ref(false)
const error = ref('')
const fields = ref<Record<string, string>>({})
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileWidget> | null>(null)

function fieldError(field: string): string {
  return fields.value[field] ?? ''
}

async function createAccount(): Promise<void> {
  error.value = ''
  fields.value = {}
  saving.value = true
  try {
    const result = await submit(clientFor('staff'), {
      name: form.name,
      email: form.email,
      password: form.password,
      passwordConfirm: form.passwordConfirm,
      terms: form.terms,
      turnstileToken: turnstileToken.value || undefined,
    })
    turnstile.value?.reset()
    if (!result.ok) {
      fields.value = result.fields
      error.value = result.failure.code === 'forbidden' ? t('registrationClosed') : t('validation')
      return
    }
    done.value = true
    form.password = ''
    form.passwordConfirm = ''
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-center text-xl font-semibold">{{ t('registrationTitle') }}</h1>
      <p v-if="!done" class="text-sm text-muted-foreground">{{ t('registrationIntro') }}</p>
      <Notice v-if="error" kind="error" :message="error" />
      <Notice v-if="done" kind="status" :message="t('registrationDone')" data-testid="registration-done" />

      <form v-if="!done" class="flex flex-col gap-3" data-testid="registration-form" @submit.prevent="createAccount">
        <label class="block text-sm">
          {{ t('name') }}
          <input v-model="form.name" required data-testid="registration-name" class="ui-field mt-1 block" />
          <span v-if="fieldError('name')" class="mt-1 block text-sm text-destructive">{{ fieldError('name') }}</span>
        </label>
        <label class="block text-sm">
          {{ t('email') }}
          <input v-model="form.email" type="email" required data-testid="registration-email" class="ui-field mt-1 block" />
          <span v-if="fieldError('email')" class="mt-1 block text-sm text-destructive">{{ fieldError('email') }}</span>
        </label>
        <label class="block text-sm">
          {{ t('password') }}
          <input v-model="form.password" type="password" required data-testid="registration-password" class="ui-field mt-1 block" />
          <span v-if="fieldError('password')" class="mt-1 block text-sm text-destructive">{{ fieldError('password') }}</span>
        </label>
        <label class="block text-sm">
          {{ t('confirmPassword') }}
          <input v-model="form.passwordConfirm" type="password" required data-testid="registration-password-confirm" class="ui-field mt-1 block" />
        </label>
        <label class="flex items-start gap-3 text-sm">
          <input v-model="form.terms" type="checkbox" required data-testid="registration-terms" />
          <span>
            {{ t('registrationTerms') }}
            <a class="text-primary underline" href="/terms.html" target="_blank" rel="noopener noreferrer">{{ t('legalTerms') }}</a>
            {{ t('and') }}
            <a class="text-primary underline" href="/privacy.html" target="_blank" rel="noopener noreferrer">{{ t('legalPrivacy') }}</a>
          </span>
        </label>
        <span v-if="fieldError('terms')" class="text-sm text-destructive">{{ fieldError('terms') }}</span>
        <TurnstileWidget ref="turnstile" action="register" @update:token="turnstileToken = $event" />
        <button type="submit" class="ui-button ui-button-primary" :disabled="saving" data-testid="registration-submit">
          {{ saving ? t('working') : t('registrationCreate') }}
        </button>
      </form>

      <RouterLink class="text-sm text-primary underline" :to="{ path: '/login' }">{{ t('signIn') }}</RouterLink>
    </div>
  </AuthLayout>
</template>
