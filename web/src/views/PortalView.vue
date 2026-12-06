<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { browserStorage, clientFor } from '@/auth/clients'
import { isCompanySlug, OTP_LENGTH, type PortalAudience } from '@/auth/constants'
import { companyBySlug, fetchMe, portalDecision, portalPath } from '@/auth/me'
import {
  clearActivePortalCompany,
  completePortalSignIn,
  readActivePortalCompany,
  requestPortalOtp,
  writeActivePortalCompany,
  type PortalChallenge,
} from '@/auth/portal'
import { rememberMe, signOut, validateSession } from '@/auth/session'
import { tokenAcceptable } from '@/auth/session-store'
import type { AuthFailure, Me } from '@/auth/types'
import AuthLayout from '@/components/AuthLayout.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import Notice from '@/components/Notice.vue'
import { formatRemaining } from '@/format'
import { failureMessageKey } from '@/i18n/failure'
import { createPortalApi, PortalApiError, type PortalApi } from '@/portal/api'
import EmployeeInfoView from '@/portal/EmployeeInfoView.vue'
import EmployeePortalDashboard from '@/portal/EmployeePortalDashboard.vue'
import EmployeeTimeOffView from '@/portal/EmployeeTimeOffView.vue'
import EmployeeTimeView from '@/portal/EmployeeTimeView.vue'
import PortalDashboard from '@/portal/PortalDashboard.vue'
import PortalInvoiceView from '@/portal/PortalInvoiceView.vue'
import PortalPay from '@/portal/PortalPay.vue'
import PortalStatementView from '@/portal/PortalStatementView.vue'

const props = defineProps<{
  audience: PortalAudience
  login: boolean
  /** Screen mounted by the router for the customer or employee portal. */
  screen?: 'dashboard' | 'invoice' | 'statement' | 'pay' | 'info' | 'time' | 'time-off'
  api?: PortalApi
}>()

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const mode = ref<'loading' | 'email' | 'code' | 'home' | 'switch' | 'denied' | 'error'>('loading')
const email = ref('')
const code = ref('')
const pending = ref(false)
const password = ref('')
const passwordPending = ref(false)
const passwordFailure = ref('')
const failure = ref<AuthFailure | null>(null)
const info = ref('')
const challenge = ref<PortalChallenge | null>(null)
const me = ref<Me | null>(null)
const now = ref(Date.now())
const codeInput = ref<HTMLInputElement | null>(null)
let timer = 0
let generation = 0

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const title = computed(() => (props.audience === 'customer' ? t('customerPortal') : t('employeePortal')))
const requested = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))
const activeSlug = computed(() => readActivePortalCompany(browserStorage(), props.audience))
const activeCompany = computed(() => (me.value && activeSlug.value ? companyBySlug(me.value, activeSlug.value) : undefined))
const errorText = computed(() => (failure.value ? t(failureMessageKey(failure.value.code)) : ''))
const remaining = computed(() => (challenge.value ? formatRemaining(challenge.value.expiresAt - now.value) : ''))

watch(() => [route.fullPath, props.audience, props.login], () => {
  void load()
}, { immediate: true })

watch(mode, async (value) => {
  if (value !== 'code') {
    return
  }
  await nextTick()
  codeInput.value?.focus()
})

async function load(): Promise<void> {
  const current = ++generation
  stopTimer()
  pending.value = false
  challenge.value = null
  code.value = ''
  failure.value = null
  info.value = ''
  passwordFailure.value = ''
  password.value = ''
  mode.value = 'loading'
  if (!isCompanySlug(slug.value)) {
    await router.replace({ name: 'not-found' })
    return
  }
  const client = clientFor(props.audience)
  if (!tokenAcceptable(client.authStore.token)) {
    me.value = null
    mode.value = 'email'
    return
  }
  try {
    const session = await validateSession(props.audience)
    if (current !== generation) {
      return
    }
    me.value = session
    const decision = portalDecision(session, slug.value, readActivePortalCompany(browserStorage(), props.audience))
    if (decision === 'enter') {
      writeActivePortalCompany(browserStorage(), props.audience, slug.value)
      if (props.login) {
        const home = portalPath(props.audience, slug.value)
        if (home) {
          await router.replace(home)
          return
        }
      }
      mode.value = 'home'
      return
    }
    mode.value = decision
  } catch (err) {
    if (current !== generation) {
      return
    }
    const codeName = failureCode(err)
    if (codeName === 'network' || codeName === 'unexpected') {
      mode.value = 'error'
      return
    }
    mode.value = 'email'
  }
}

async function onEmail(): Promise<void> {
  failure.value = null
  info.value = ''
  passwordFailure.value = ''
  password.value = ''
  pending.value = true
  const current = generation
  const result = await requestPortalOtp(clientFor(props.audience), props.audience, email.value)
  if (current !== generation) {
    return
  }
  pending.value = false
  if (!result.ok) {
    failure.value = result.failure
    return
  }
  challenge.value = result.challenge
  info.value = t('portalSent')
  mode.value = 'code'
  startTimer()
}

async function onPassword(): Promise<void> {
  if (props.audience !== 'employee') {
    return
  }
  failure.value = null
  info.value = ''
  passwordFailure.value = ''
  pending.value = true
  passwordPending.value = true
  const current = generation
  try {
    const result = await (props.api ?? createPortalApi('employee')).employeePasswordSignIn(
      slug.value,
      email.value,
      password.value,
    )
    if (current !== generation) {
      return
    }
    password.value = ''
    const client = clientFor('employee')
    client.authStore.save(result.token)
    const session = await fetchMe(client)
    if (current !== generation) {
      return
    }
    if (session.audience !== 'employee') {
      client.authStore.clear()
      passwordFailure.value = t('employeeLoginError')
      return
    }
    rememberMe(session)
    me.value = session
    const decision = portalDecision(session, slug.value, null)
    if (decision === 'denied') {
      mode.value = 'denied'
      return
    }
    writeActivePortalCompany(browserStorage(), 'employee', slug.value)
    if (props.login) {
      const home = portalPath('employee', slug.value)
      if (home) {
        await router.replace(home)
        return
      }
    }
    mode.value = 'home'
  } catch (err) {
    if (current !== generation) {
      return
    }
    password.value = ''
    if (err instanceof PortalApiError && err.message) {
      passwordFailure.value = err.message
    } else {
      passwordFailure.value = t('employeeLoginError')
    }
  } finally {
    if (current === generation) {
      pending.value = false
      passwordPending.value = false
    }
  }
}

async function onCode(): Promise<void> {
  if (!challenge.value) {
    mode.value = 'email'
    return
  }
  failure.value = null
  pending.value = true
  const current = generation
  const result = await completePortalSignIn(clientFor(props.audience), props.audience, challenge.value, code.value)
  if (current !== generation) {
    return
  }
  pending.value = false
  if (!result.ok) {
    if (clientFor(props.audience).authStore.isValid && (result.failure.code === 'network' || result.failure.code === 'unexpected')) {
      mode.value = 'error'
      return
    }
    failure.value = result.failure
    code.value = ''
    if (result.restart) {
      challenge.value = null
      mode.value = 'email'
      stopTimer()
    }
    return
  }
  rememberMe(result.me)
  me.value = result.me
  stopTimer()
  const decision = portalDecision(result.me, slug.value, null)
  if (decision === 'denied') {
    mode.value = 'denied'
    return
  }
  writeActivePortalCompany(browserStorage(), props.audience, slug.value)
  if (props.login) {
    const home = portalPath(props.audience, slug.value)
    if (home) {
      await router.replace(home)
      return
    }
  }
  mode.value = 'home'
}

async function onResend(): Promise<void> {
  failure.value = null
  passwordFailure.value = ''
  pending.value = true
  const current = generation
  const result = await requestPortalOtp(clientFor(props.audience), props.audience, email.value)
  if (current !== generation) {
    return
  }
  pending.value = false
  if (!result.ok) {
    failure.value = result.failure
    return
  }
  challenge.value = result.challenge
  info.value = t('portalSent')
  startTimer()
}

function confirmSwitch(): void {
  writeActivePortalCompany(browserStorage(), props.audience, slug.value)
  mode.value = 'home'
  if (props.login) {
    const home = portalPath(props.audience, slug.value)
    if (home) {
      void router.replace(home)
    }
  }
}

function stay(): void {
  const current = activeSlug.value
  if (!current) {
    return
  }
  const path = portalPath(props.audience, current)
  if (path) {
    void router.push(path)
  }
}

async function onSignOut(): Promise<void> {
  if (props.audience === 'employee' && slug.value) {
    try {
      await (props.api ?? createPortalApi('employee')).logoutEmployee(slug.value)
    } catch {
      // The local token is cleared even when the server call is offline.
    }
  }
  signOut(props.audience)
  clearActivePortalCompany(browserStorage(), props.audience)
  me.value = null
  challenge.value = null
  code.value = ''
  password.value = ''
  passwordFailure.value = ''
  mode.value = 'email'
  stopTimer()
}

function useDifferentEmail(): void {
  challenge.value = null
  code.value = ''
  info.value = ''
  failure.value = null
  passwordFailure.value = ''
  password.value = ''
  mode.value = 'email'
  stopTimer()
}

function startTimer(): void {
  stopTimer()
  now.value = Date.now()
  timer = window.setInterval(() => {
    now.value = Date.now()
    if (challenge.value && now.value >= challenge.value.expiresAt) {
      failure.value = { code: 'challenge_expired', status: 400, message: '' }
      challenge.value = null
      mode.value = 'email'
      stopTimer()
    }
  }, 1000)
}

function stopTimer(): void {
  if (timer) {
    window.clearInterval(timer)
    timer = 0
  }
}

function failureCode(err: unknown): string {
  if (err && typeof err === 'object' && 'code' in err) {
    return String((err as { code: unknown }).code)
  }
  return ''
}

onBeforeUnmount(() => {
  generation++
  stopTimer()
})
</script>

<template>
  <AuthLayout v-if="mode === 'loading' || mode === 'email' || mode === 'code' || mode === 'error'">
    <p v-if="mode === 'loading'" role="status">{{ t('loading') }}</p>
    <div v-else-if="mode === 'error'" class="flex flex-col gap-4">
      <h1 class="text-xl font-semibold">{{ title }}</h1>
      <Notice kind="error" :message="t('sessionErrorBody')" />
      <button class="text-sm text-primary underline-offset-2 hover:underline" type="button" @click="load">{{ t('retry') }}</button>
    </div>
    <div v-else-if="mode === 'email' && audience === 'employee'" class="flex flex-col gap-4">
      <div>
        <h1 class="text-xl font-semibold">{{ t('employeeLoginHeading') }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('employeeLoginIntro') }}</p>
      </div>
      <form class="flex flex-col gap-4" data-test="employee-password-form" @submit.prevent="onPassword">
        <Notice kind="error" :message="passwordFailure || errorText" />
        <label class="grid gap-1 text-sm font-medium" for="portal-email">
          <span>{{ t('email') }}</span>
          <input id="portal-email" v-model="email" class="ui-field" type="email" autocomplete="username" required autofocus data-test="employee-email" />
        </label>
        <label class="grid gap-1 text-sm font-medium" for="employee-password">
          <span>{{ t('password') }}</span>
          <input id="employee-password" v-model="password" class="ui-field" type="password" autocomplete="current-password" required data-test="employee-password" />
        </label>
        <button class="ui-button ui-button-primary w-full" type="submit" :disabled="pending || passwordPending" data-test="employee-password-submit">
          {{ pending || passwordPending ? t('working') : t('signIn') }}
        </button>
      </form>
      <div class="flex items-center gap-3 text-xs uppercase text-muted-foreground">
        <span class="h-px flex-1 bg-border" />
        {{ t('employeeLoginOr') }}
        <span class="h-px flex-1 bg-border" />
      </div>
      <p class="text-sm text-muted-foreground">{{ t('employeeLoginForgot') }}</p>
      <button class="ui-button ui-button-outline w-full" type="button" :disabled="pending" data-test="employee-login-code" @click="onEmail">
        {{ pending ? t('working') : t('employeeLoginCode') }}
      </button>
    </div>
    <form v-else-if="mode === 'email'" class="flex flex-col gap-4" @submit.prevent="onEmail">
      <div>
        <h1 class="text-xl font-semibold">{{ title }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('portalIntro', { company: slug }) }}</p>
      </div>
      <Notice kind="error" :message="errorText" />
      <label class="grid gap-1 text-sm font-medium" for="portal-email">
        <span>{{ t('email') }}</span>
        <input id="portal-email" v-model="email" class="ui-field" type="email" autocomplete="username" required autofocus :data-test="`${audience}-email`" />
      </label>
      <button class="ui-button ui-button-primary w-full" type="submit" :disabled="pending">
        {{ pending ? t('working') : t('sendCode') }}
      </button>
    </form>
    <form v-else class="flex flex-col gap-4" @submit.prevent="onCode">
      <div>
        <h1 class="text-xl font-semibold">{{ t('otpTitle') }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('portalSent') }}</p>
        <p class="mt-1 text-sm">{{ t('expiresIn', { time: remaining }) }}</p>
      </div>
      <Notice kind="error" :message="errorText" />
      <Notice kind="status" :message="info" />
      <label class="grid gap-1 text-sm font-medium" for="portal-otp">
        <span>{{ t('otpLabel') }}</span>
        <input
          id="portal-otp"
          ref="codeInput"
          v-model="code"
          class="ui-field font-mono tracking-widest"
          type="text"
          inputmode="numeric"
          autocomplete="one-time-code"
          spellcheck="false"
          maxlength="8"
          pattern="[0-9]*"
          required
        />
      </label>
      <button class="ui-button ui-button-primary w-full" type="submit" :disabled="pending || code.trim().length !== OTP_LENGTH">
        {{ pending ? t('working') : t('verify') }}
      </button>
      <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
        <button class="text-primary underline-offset-2 hover:underline" type="button" :disabled="pending" @click="onResend">{{ t('resendCode') }}</button>
        <button class="text-primary underline-offset-2 hover:underline" type="button" @click="useDifferentEmail">{{ t('useDifferentEmail') }}</button>
      </div>
    </form>
  </AuthLayout>

  <div v-else class="min-h-screen bg-background text-foreground">
    <a class="skip-link" href="#main">{{ t('skip') }}</a>
    <header class="border-b border-border bg-card">
      <div class="mx-auto flex max-w-4xl items-center gap-3 px-4 py-4 sm:px-6">
        <RouterLink :to="portalPath(audience, slug) ?? '/'" class="min-w-0 flex-1 truncate text-lg font-semibold">
          {{ requested?.name || title }}
        </RouterLink>
        <span v-if="me?.name" class="hidden max-w-[16rem] truncate text-sm text-muted-foreground sm:inline">{{ me.name }}</span>
        <button type="button" class="ui-button ui-button-sm ui-button-ghost shrink-0" @click="onSignOut"><UiIcon name="arrow-right-start-on-rectangle" />{{ t('signOut') }}</button>
      </div>
    </header>
    <main id="main" tabindex="-1" class="mx-auto max-w-4xl px-4 py-8 sm:px-6">
      <div v-if="mode === 'switch'" class="flex max-w-xl flex-col gap-4">
        <h1 class="text-2xl font-semibold">{{ t('switchTitle') }}</h1>
        <p>{{ t('switchBody', { active: activeCompany?.name ?? activeSlug, requested: requested?.name ?? slug }) }}</p>
        <button class="inline-flex h-11 items-center justify-center rounded-md bg-primary px-4 font-medium text-primary-foreground" type="button" @click="confirmSwitch">
          {{ t('switchConfirm', { requested: requested?.name ?? slug }) }}
        </button>
        <button class="text-sm text-primary underline-offset-2 hover:underline" type="button" @click="stay">
          {{ t('stay', { active: activeCompany?.name ?? activeSlug }) }}
        </button>
      </div>
      <div v-else-if="mode === 'denied'" class="flex max-w-xl flex-col gap-4">
        <h1 class="text-2xl font-semibold">{{ title }}</h1>
        <Notice kind="error" :message="t('portalDenied')" />
        <div v-if="me && me.companies.length > 0">
          <h2 class="text-sm font-medium">{{ t('otherCompanies') }}</h2>
          <ul class="mt-2 divide-y divide-border rounded-lg border border-border">
            <li v-for="company in me.companies" :key="company.id">
              <RouterLink class="block px-4 py-3 hover:bg-muted" :to="portalPath(audience, company.slug) ?? '/'">
                {{ company.name }}
              </RouterLink>
            </li>
          </ul>
        </div>
        <button class="text-sm text-primary underline-offset-2 hover:underline" type="button" @click="onSignOut">{{ t('signOut') }}</button>
      </div>
      <div v-else>
        <p v-if="me" class="mb-4 text-xs text-muted-foreground">{{ t('signedInAs', { email: me.email }) }}</p>

        <PortalDashboard v-if="audience === 'customer' && (screen ?? 'dashboard') === 'dashboard'" :slug="slug" :api="props.api" />
        <PortalInvoiceView
          v-else-if="audience === 'customer' && screen === 'invoice'"
          :slug="slug"
          :api="props.api"
        />
        <PortalPay v-else-if="audience === 'customer' && screen === 'pay'" :key="slug" :slug="slug" :api="props.api" />
        <PortalStatementView
          v-else-if="audience === 'customer' && screen === 'statement'"
          :slug="slug"
          :api="props.api"
        />

        <EmployeePortalDashboard
          v-else-if="audience === 'employee' && (screen ?? 'dashboard') === 'dashboard'"
          :slug="slug"
          :api="props.api"
        />
        <EmployeeInfoView
          v-else-if="audience === 'employee' && screen === 'info'"
          :slug="slug"
          :api="props.api"
        />
        <EmployeeTimeView
          v-else-if="audience === 'employee' && screen === 'time'"
          :slug="slug"
          :api="props.api"
        />
        <EmployeeTimeOffView
          v-else-if="audience === 'employee' && screen === 'time-off'"
          :slug="slug"
          :api="props.api"
        />
      </div>
    </main>
  </div>
</template>
