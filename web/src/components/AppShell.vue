<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { clientFor } from '@/auth/clients'
import { cachedMe, signOut } from '@/auth/session'
import { companyApi } from '@/companies/api'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import StaffUserMenu from '@/components/StaffUserMenu.vue'
import SidebarCalculator from '@/components/SidebarCalculator.vue'
import { settingsApi, type SettingsApi } from '@/settings/api'
import { navigationUpdatedEvent, workspaceApi, type Navigation, type SearchResponse, type WorkspaceApi } from '@/workspace/api'

const props = defineProps<{ workspaceApi?: WorkspaceApi; settings?: SettingsApi }>()
const api = props.workspaceApi ?? workspaceApi
const shellSettings = props.settings ?? settingsApi

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const navigation = ref<Navigation | null>(null)
const showAllKey = 'lineledger.sidebar-show-all'
const showAll = ref(readShowAll())

function readShowAll(): boolean {
  try {
    return localStorage.getItem(showAllKey) === '1'
  } catch {
    return false
  }
}

function toggleShowAll(): void {
  showAll.value = !showAll.value
  try {
    localStorage.setItem(showAllKey, showAll.value ? '1' : '0')
  } catch {
    // Keep the choice for this visit.
  }
  void loadNavigation()
}

const query = ref('')
const results = ref<SearchResponse | null>(null)
const searching = ref(false)
const searchError = ref('')
const searchOpen = ref(false)
const activeResult = ref(-1)
const searchInput = ref<HTMLInputElement | null>(null)
const searchResults = computed(() => results.value?.groups.flatMap((group) => group.results) ?? [])
const openMenu = ref<'company' | 'user' | 'mobile-user' | null>(null)
const mobileOpen = ref(false)
const mobileToggle = ref<HTMLButtonElement | null>(null)
const mobileClose = ref<HTMLButtonElement | null>(null)
const sidebar = ref<HTMLElement | null>(null)
const switchError = ref(false)
const switching = ref(false)
let navigationGeneration = 0
const groupStorageKey = 'lineledger.sidebar-groups'

function rememberedGroups(): Set<string> {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(groupStorageKey) ?? 'null')
    if (Array.isArray(value)) return new Set(value.filter((key): key is string => typeof key === 'string'))
  } catch {
    // A blocked store does not prevent the sidebar from opening.
  }
  return new Set(['banking', 'customers', 'vendors'])
}
const openGroups = ref(rememberedGroups())

function toggleGroup(key: string): void {
  const groups = new Set(openGroups.value)
  if (groups.has(key)) groups.delete(key)
  else groups.add(key)
  openGroups.value = groups
  try {
    localStorage.setItem(groupStorageKey, JSON.stringify([...groups]))
  } catch {
    // Keep the preference for this visit.
  }
}

function initials(name: string): string {
  return name.trim().split(/\s+/).slice(0, 2).map((word) => word[0]).join('').toUpperCase()
}

function dismissMenu(): void {
  if (!openMenu.value) return
  const trigger = document.getElementById(`shell-menu-${openMenu.value}`)
  openMenu.value = null
  trigger?.focus()
}

function closeMobile(restoreFocus = true): void {
  if (!mobileOpen.value) return
  mobileOpen.value = false
  openMenu.value = null
  if (restoreFocus) void nextTick(() => mobileToggle.value?.focus())
}

async function showMobile(): Promise<void> {
  mobileOpen.value = true
  openMenu.value = null
  await nextTick()
  mobileClose.value?.focus()
}

function trapMobileFocus(event: KeyboardEvent): void {
  if (!mobileOpen.value) return
  const targets = [...sidebar.value?.querySelectorAll<HTMLElement>('a[href], button:not(:disabled)') ?? []]
    .filter((element) => element.getClientRects().length > 0)
  const boundary = event.shiftKey ? targets.at(0) : targets.at(-1)
  if (document.activeElement === boundary) {
    event.preventDefault()
    ;(event.shiftKey ? targets.at(-1) : targets.at(0))?.focus()
  }
}

function onShellOutside(event: PointerEvent): void {
  if (openMenu.value && event.target instanceof Element && !event.target.closest('[data-shell-menu]')) {
    openMenu.value = null
  }
}

function onDesktopChange(event: MediaQueryListEvent): void {
  if (event.matches) closeMobile(false)
  openMenu.value = null
}
let searchTimer: ReturnType<typeof setTimeout> | null = null
let searchGeneration = 0

const slug = computed(() => typeof route.params.company === 'string' ? route.params.company : me.value?.current_company ?? '')
const canNavigate = computed(() => /^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(slug.value))
const dashboardPath = computed(() => (canNavigate.value ? `/${slug.value}/dashboard` : '/companies'))
const me = computed(() => cachedMe('staff'))
const companies = computed(() => me.value?.companies ?? [])
const currentCompanySlug = computed(() => slug.value || me.value?.current_company || '')
const currentCompany = computed(() => companies.value.find((company) => company.slug === currentCompanySlug.value))
const userName = computed(() => me.value?.name || me.value?.email || '')
const supportEnabled = computed(() => navigation.value?.support_enabled !== false)
const supportUnread = computed(() => navigation.value?.support_unread ?? 0)
const activeItem = computed(() => {
  const items = navigation.value?.groups.flatMap((group) => group.items) ?? []
  return items.filter((item) => {
    const target = router.resolve(item.path)
    const onPath = route.path === target.path || route.path.startsWith(target.path + '/') ||
      (item.key === 'banking.register' && route.path.startsWith(`/${slug.value}/banking/`))
    return onPath && Object.entries(target.query).every(([key, value]) => route.query[key] === value)
  }).sort((a, b) => b.path.length - a.path.length)[0]?.key
})

// ---------------------------------------------------------------------------
// Per-user shell preferences: the sidebar calculator and Escape-goes-back.
// Saved on the users row by Settings -> Appearance; fetched once per shell.
// ---------------------------------------------------------------------------
const calculatorMode = ref<'standard' | 'adding_machine'>('standard')
const escapeGoesBack = ref(true)

const calculatorOpen = ref(false)
const calculatorTarget = ref<HTMLInputElement | HTMLTextAreaElement | null>(null)
const formDirty = ref(false)
let shellInteracted = false

function rememberCalculatorTarget(event: FocusEvent): void {
  const field = event.target
  if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) {
    const editable = field instanceof HTMLTextAreaElement || /^(text|number|search|tel|url|email)$/.test(field.type)
    if (editable && !field.readOnly && !field.disabled && !field.closest('dialog')) calculatorTarget.value = field
  }
}

async function loadShellPreferences(): Promise<void> {
  if (!hasStaffSession()) return
  try {
    const appearance = await shellSettings.getAppearance()
    calculatorMode.value = appearance.calculator_mode
    escapeGoesBack.value = appearance.escape_goes_back
  } catch {
    // Defaults apply when preferences cannot be read.
  }
}

function tracksShellEdits(el: EventTarget | null): boolean {
  return el instanceof Element
    && el.closest('form') !== null
    && el.closest('dialog') === null
    && !el.matches('input[type="search"]')
}

function onShellPointer(): void {
  shellInteracted = true
}

function onShellEdit(event: Event): void {
  if (shellInteracted && tracksShellEdits(event.target)) {
    formDirty.value = true
  }
}

function onShellKeydown(event: KeyboardEvent): void {
  if (canNavigate.value && (event.metaKey || event.ctrlKey) && !event.altKey && event.key.toLowerCase() === 'k') {
    if (calculatorOpen.value || document.querySelector('[data-testid="period-lock-dialog"]')) return
    event.preventDefault()
    void openSearch()
    return
  }
  if (event.key !== 'Escape' && event.key !== 'Esc') {
    return
  }
  if (event.repeat || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey || event.isComposing) {
    return
  }
  if (searchOpen.value || calculatorOpen.value) {
    event.preventDefault()
    if (searchOpen.value) closeSearch()
    else calculatorOpen.value = false
    return
  }
  if (document.querySelector('dialog[open], [role="dialog"]:not(#staff-sidebar)') || event.defaultPrevented) return
  if (openMenu.value || mobileOpen.value) {
    event.preventDefault()
    if (openMenu.value) dismissMenu()
    else closeMobile()
    return
  }
  if (!escapeGoesBack.value) return
  const target = event.target
  if (target instanceof HTMLInputElement && target.type === 'search' && target.value !== '') {
    return
  }
  if (formDirty.value) {
    const message = t('shellUnsavedChanges')
    const confirm = window.confirm
    if (typeof confirm === 'function' && !confirm.call(window, message)) {
      event.preventDefault()
      return
    }
    formDirty.value = false
  }
  const before = window.location.pathname + window.location.search
  window.setTimeout(() => {
    if (window.location.pathname + window.location.search === before) {
      router.back()
    }
  }, 0)
}

watch(
  () => route.fullPath,
  () => {
    formDirty.value = false
    calculatorTarget.value = null
    shellInteracted = false
    openMenu.value = null
    closeMobile(false)
  },
)

onMounted(() => {
  void loadShellPreferences()
  window.addEventListener('keydown', onShellKeydown, true)
  window.addEventListener(navigationUpdatedEvent, loadNavigation)
  document.addEventListener('keydown', onShellPointer, true)
  document.addEventListener('pointerdown', onShellPointer, true)
  document.addEventListener('pointerdown', onShellOutside)
  window.matchMedia?.('(min-width: 64rem)').addEventListener('change', onDesktopChange)
  document.addEventListener('input', onShellEdit, true)
  document.addEventListener('focusin', rememberCalculatorTarget)
  document.addEventListener('change', onShellEdit, true)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onShellKeydown, true)
  window.removeEventListener(navigationUpdatedEvent, loadNavigation)
  document.removeEventListener('keydown', onShellPointer, true)
  document.removeEventListener('pointerdown', onShellPointer, true)
  document.removeEventListener('pointerdown', onShellOutside)
  window.matchMedia?.('(min-width: 64rem)').removeEventListener('change', onDesktopChange)
  closeSearch()
  document.removeEventListener('input', onShellEdit, true)
  document.removeEventListener('focusin', rememberCalculatorTarget)
  document.removeEventListener('change', onShellEdit, true)
})

async function onSwitchCompany(target: string): Promise<void> {
  if (!target || target === currentCompanySlug.value || switching.value) return
  switching.value = true
  switchError.value = false
  try {
    const result = await companyApi.switchCompany(target, currentCompanySlug.value)
    window.location.assign(result.next)
  } catch {
    switchError.value = true
  } finally {
    switching.value = false
  }
}

function hasStaffSession(): boolean {
  return Boolean(clientFor('staff').authStore.token)
}

async function loadNavigation(): Promise<void> {
  const generation = ++navigationGeneration
  if (!canNavigate.value || !hasStaffSession()) {
    navigation.value = null
    return
  }
  try {
    const next = await (showAll.value ? api.navigation(slug.value, true) : api.navigation(slug.value))
    if (generation === navigationGeneration) navigation.value = next
  } catch {
    if (generation === navigationGeneration) navigation.value = null
  }
}

async function openSearch(): Promise<void> {
  openMenu.value = null
  searchOpen.value = true
  await nextTick()
  searchInput.value?.focus()
}

function scheduleSearch(): void {
  if (searchTimer) clearTimeout(searchTimer)
  const generation = ++searchGeneration
  const term = query.value.trim()
  searchError.value = ''
  activeResult.value = -1
  results.value = null
  searching.value = term.length >= 2 && canNavigate.value
  if (!searching.value) return
  searchTimer = setTimeout(() => {
    void runSearch(term, generation)
  }, 250)
}

async function runSearch(term: string, generation: number): Promise<void> {
  try {
    const found = await api.search(slug.value, term)
    if (generation === searchGeneration) results.value = found
  } catch {
    if (generation === searchGeneration) searchError.value = t('searchUnavailable')
  } finally {
    if (generation === searchGeneration) searching.value = false
  }
}

function closeSearch(): void {
  if (searchTimer) clearTimeout(searchTimer)
  ++searchGeneration
  searchOpen.value = false
  searching.value = false
  query.value = ''
  results.value = null
  activeResult.value = -1
}

function onSearchKey(event: KeyboardEvent): void {
  const hits = searchResults.value
  if (!hits.length) return
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const direction = event.key === 'ArrowDown' ? 1 : -1
    const index = activeResult.value < 0 && direction < 0 ? 0 : activeResult.value
    activeResult.value = (index + direction + hits.length) % hits.length
    document.getElementById(`shell-search-result-${activeResult.value}`)?.scrollIntoView({ block: 'nearest' })
  } else if (event.key === 'Enter' && activeResult.value >= 0) {
    const result = hits[activeResult.value]
    if (!result) return
    event.preventDefault()
    closeSearch()
    void router.push(result.path)
  }
}

async function onSignOut(): Promise<void> {
  openMenu.value = null
  signOut('staff')
  await router.push({ name: 'staff-login' })
}

watch(
  slug,
  () => {
    navigation.value = null
    void loadNavigation()
    closeSearch()
  },
)

onMounted(loadNavigation)
</script>

<template>
  <div class="min-h-svh bg-background text-foreground lg:grid lg:grid-cols-[16rem_minmax(0,1fr)]">
    <a class="skip-link" href="#main">{{ t('skip') }}</a>

    <div v-if="mobileOpen" class="fixed inset-0 z-30 bg-black/40 lg:hidden" aria-hidden="true" @click="closeMobile()" />
    <aside
      id="staff-sidebar"
      ref="sidebar"
      class="fixed inset-y-0 left-0 z-40 min-h-0 w-64 flex-col border-e border-sidebar-border bg-sidebar text-sidebar-foreground lg:sticky lg:top-0 lg:z-auto lg:flex lg:h-svh"
      :class="mobileOpen ? 'flex' : 'hidden'"
      :role="mobileOpen ? 'dialog' : undefined"
      :aria-modal="mobileOpen || undefined"
      :aria-label="t('navigationLabel')"
      @keydown.tab="trapMobileFocus"
    >
      <div class="flex items-center gap-1 ps-5 pe-2 pt-5">
        <UiDropdown
          class="flex-1"
          data-shell-menu
          :open="openMenu === 'company'"
          @toggle="openMenu = openMenu === 'company' ? null : 'company'"
          @close="openMenu = null"
        >
          <template #trigger="{ expanded }">
            <button id="shell-menu-company" type="button" class="ui-button ui-button-ghost w-full justify-start ps-3 pe-1" :aria-expanded="expanded" data-testid="company-switcher-trigger" @click="openMenu = expanded ? null : 'company'">
              <span class="grid size-6 shrink-0 place-items-center overflow-hidden rounded bg-zinc-900 text-[10px] font-semibold text-white"
                :style="{ color: navigation?.company_text_color, backgroundColor: navigation?.company_background_color }">
                <img v-if="navigation?.company_logo_url" :src="navigation.company_logo_url" alt="" class="size-full object-cover" />
                <template v-else>{{ navigation?.company_initials || initials(currentCompany?.name || t('appName')) }}</template>
              </span>
              <span class="flex-1 truncate text-left font-semibold">{{ navigation?.company_display_name || currentCompany?.name || t('settingsSwitchCompany') }}</span>
              <UiIcon name="chevrons-up-down" />
            </button>
          </template>
          <p class="px-2 py-1 text-xs font-medium text-muted-foreground">Organizations</p>
          <div class="max-h-52 overflow-auto" data-testid="company-switcher">
            <button v-for="company in companies" :key="company.id" type="button" class="ui-menu-item justify-between" :disabled="switching" :aria-current="company.slug === currentCompanySlug ? 'true' : undefined" data-testid="company-switcher-item" @click="onSwitchCompany(company.slug)">
              <span class="truncate">{{ company.name }}</span>
              <UiIcon v-if="company.slug === currentCompanySlug" name="check" />
            </button>
          </div>
          <p v-if="switchError" class="px-2 py-1 text-sm text-destructive" role="alert">Could not switch companies.</p>
          <div class="mt-1 border-t border-border pt-1">
            <RouterLink to="/companies" class="ui-menu-item"><UiIcon name="building-library" />{{ t('companies') }}</RouterLink>
            <RouterLink to="/companies/new" class="ui-menu-item" data-testid="company-switcher-new-company"><UiIcon name="plus" />New organization</RouterLink>
          </div>
        </UiDropdown>
        <button ref="mobileClose" type="button" class="ui-button ui-button-icon ui-button-ghost lg:hidden" :aria-label="t('close')" @click="closeMobile()">
          <UiIcon name="x-mark" />
        </button>
      </div>

      <div class="flex gap-2 px-6 pt-6 pb-5">
        <button v-if="canNavigate" type="button" class="ui-button ui-button-outline h-[34px] min-h-0 flex-1 justify-start gap-2 text-muted-foreground" aria-haspopup="dialog" aria-keyshortcuts="Meta+K Control+K" data-testid="global-search-trigger" @click="openSearch">
          <UiIcon name="magnifying-glass" /> <span class="flex-1 text-left">Search…</span>
          <kbd class="rounded border border-border bg-muted px-1 text-[10px] leading-tight">⌘K</kbd>
        </button>
        <button type="button" class="ui-button ui-button-icon ui-button-outline size-[34px] min-h-0 text-zinc-500" :aria-label="t('calculator')" :title="t('calculator')" aria-haspopup="dialog" data-testid="calculator-trigger" @click="calculatorOpen = true">
          <UiIcon name="calculator" />
        </button>
      </div>

      <div class="min-h-0 flex-1 overflow-y-auto px-4 pb-3">
        <nav :aria-label="t('appName')" class="grid gap-0.5">
          <RouterLink :to="dashboardPath" class="ui-sidebar-item">
            <UiIcon name="home" />{{ t('dashboard') }}
          </RouterLink>
          <RouterLink v-if="canNavigate" :to="`/${slug}/insights`" class="ui-sidebar-item" data-testid="sidebar-insights">
            <UiIcon name="sparkles" />Insights
          </RouterLink>
        </nav>
        <nav v-if="navigation?.groups.length" class="mt-0.5 grid gap-0.5" :aria-label="t('navigationLabel')" data-testid="workspace-navigation">
          <div v-for="group in navigation.groups" :key="group.key" :data-sidebar-group="group.key">
            <button type="button" class="ui-sidebar-item" :aria-expanded="openGroups.has(group.key)" :aria-controls="`sidebar-group-${group.key}`" @click="toggleGroup(group.key)">
              <UiIcon :name="openGroups.has(group.key) ? 'chevron-down' : 'chevron-right'" class="size-3.5" />
              {{ group.label }}
            </button>
            <div v-show="openGroups.has(group.key)" :id="`sidebar-group-${group.key}`" class="ms-5 grid gap-0.5 border-s border-zinc-200 ps-2 dark:border-sidebar-border">
              <template v-for="item in group.items" :key="item.key">
                <RouterLink :to="item.path" custom v-slot="{ href, navigate }">
                  <a :href="href" :aria-current="activeItem === item.key ? 'page' : undefined" class="ui-sidebar-item" @click="navigate">
                    <UiIcon :name="item.icon ?? 'document-text'" />
                    <span class="truncate">{{ item.label }}</span>
                  </a>
                </RouterLink>
              </template>
            </div>
          </div>
        </nav>
        <button v-if="navigation?.has_hidden" type="button" class="ui-sidebar-item mt-0.5" data-testid="sidebar-show-all" @click="toggleShowAll">
          <UiIcon :name="showAll ? 'eye-slash' : 'eye'" />{{ showAll ? 'Show fewer' : 'Show all sections' }}
        </button>
      </div>

      <StaffUserMenu
        class="hidden px-0 lg:mx-5 lg:mb-5 lg:mt-2 lg:block"
        :open="openMenu === 'user'" :name="userName" :email="me?.email ?? ''" :initials="initials(userName)"
        :support="supportEnabled" :unread="supportUnread" :site-admin="me?.site_admin"
        @toggle="openMenu = openMenu === 'user' ? null : 'user'" @close="openMenu = null" @sign-out="onSignOut"
      />
    </aside>

    <div class="min-w-0" :inert="mobileOpen || undefined">
      <header class="flex min-h-14 items-center gap-3 border-b border-sidebar-border bg-sidebar px-4 lg:hidden">
        <button ref="mobileToggle" type="button" class="ui-button ui-button-icon ui-button-ghost" aria-label="Open navigation" aria-controls="staff-sidebar" :aria-expanded="mobileOpen" data-testid="sidebar-toggle" @click="showMobile">
          <UiIcon name="bars-2" class="size-5" />
        </button>
        <RouterLink :to="dashboardPath" class="flex items-center gap-2 text-sm font-semibold">
          <img src="/juniper-tally.svg" width="28" height="28" alt="" />{{ t('appName') }}
        </RouterLink>
        <StaffUserMenu
          mobile class="ms-auto" :open="openMenu === 'mobile-user'" :name="userName"
          :email="me?.email ?? ''" :initials="initials(userName)" :support="supportEnabled"
          :unread="supportUnread" :site-admin="me?.site_admin"
          @toggle="openMenu = openMenu === 'mobile-user' ? null : 'mobile-user'" @close="openMenu = null" @sign-out="onSignOut"
        />
      </header>
      <main id="main" tabindex="-1" class="min-w-0 p-4 md:p-8">
        <slot />
      </main>
    </div>

    <UiModal :open="searchOpen" :label="t('searchLabel')" class="max-w-4xl" @close="closeSearch">
      <div class="flex items-center gap-2 px-4 py-2">
        <UiIcon name="magnifying-glass" class="size-5 text-muted-foreground" />
        <label class="sr-only" for="global-search">{{ t('searchLabel') }}</label>
        <input id="global-search" ref="searchInput" v-model="query" type="search" autocomplete="off" role="combobox" aria-autocomplete="list"
          :aria-controls="query.trim().length >= 2 ? 'shell-search-results' : undefined" :aria-expanded="query.trim().length >= 2"
          :aria-activedescendant="activeResult < 0 ? undefined : `shell-search-result-${activeResult}`"
          class="min-w-0 flex-1 border-0 bg-transparent px-1 text-base shadow-none" :placeholder="t('searchPlaceholder')"
          data-testid="global-search-input" @input="scheduleSearch" @keydown="onSearchKey"
        />
        <button type="button" class="ui-button ui-button-ghost ui-button-icon" :aria-label="t('close')" @click="closeSearch"><UiIcon name="x-mark" /></button>
      </div>
      <p v-if="searchOpen && query.trim().length < 2" class="border-t border-border px-4 py-6 text-center text-sm text-muted-foreground">Type at least 2 characters to search.</p>
      <div v-if="query.trim().length >= 2" class="max-h-[60dvh] overflow-y-auto border-t border-border" data-testid="global-search-results">
        <p v-if="searching" role="status" class="px-4 py-3 text-sm text-muted-foreground">{{ t('searching') }}</p>
        <p v-else-if="searchError" role="alert" class="px-4 py-3 text-sm text-destructive">{{ searchError }}</p>
        <p v-else-if="!searchResults.length" role="status" class="px-4 py-3 text-sm text-muted-foreground">{{ t('searchNoMatches') }}</p>
        <div id="shell-search-results" role="listbox" :aria-label="t('searchLabel')" class="grid gap-2 px-2 py-2">
          <div v-for="group in results?.groups ?? []" :key="group.key" role="group" :aria-label="group.label">
            <p class="px-2 py-1 text-xs font-medium text-muted-foreground" aria-hidden="true">{{ group.label }}</p>
            <RouterLink
              v-for="result in group.results"
              :id="`shell-search-result-${searchResults.indexOf(result)}`" :key="`${result.type}-${result.path}-${result.label}`" :to="result.path"
              class="ui-menu-item justify-between py-1.5" :class="{ 'bg-muted': searchResults[activeResult] === result }"
              role="option" :aria-selected="searchResults[activeResult] === result"
              data-testid="global-search-result" @click="closeSearch"
            >
              <span class="min-w-0">
                <span class="block truncate">{{ result.label }}</span>
                <span v-if="result.secondary" class="block truncate text-xs text-muted-foreground">{{ result.secondary }}</span>
              </span>
              <span class="shrink-0 text-xs text-muted-foreground">
                <span v-if="result.meta">{{ result.meta }}</span>
                <span v-if="result.amount_display" class="ml-2 tabular-nums">{{ result.amount_display }}</span>
              </span>
            </RouterLink>
          </div>
        </div>
      </div>
    </UiModal>

    <SidebarCalculator :open="calculatorOpen" :mode="calculatorMode" :target="calculatorTarget" @close="calculatorOpen = false" />
  </div>
</template>
