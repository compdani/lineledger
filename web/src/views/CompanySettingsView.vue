<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { formatShortUSDate } from '@/format'
import StripeSettings from '@/stripe/StripeSettings.vue'
import {
  companyApi,
  CompanyApiError,
  type AccountingBasis,
  type CompanyApi,
  type CompanySettings,
  type CompanySetupOptions,
} from '@/companies/api'
import {
  companyAdminApi,
  companyRoles,
  companySections,
  type BrandingLogoKind,
  type CompanyAdminApi,
  type CompanyBranding,
  type CompanyInvitation,
  type CompanyMember,
  type CompanyRole,
  type CompanySection,
} from '@/companies/admin'
import { editLocks, type EditLocksApi } from '@/editlock/api'
import { clearCompanyFeaturesCache } from '@/companies/features'
import { useServerEditLock } from '@/editlock/useEditLock'

type Tab = 'general' | 'members' | 'invitations' | 'branding'

const props = defineProps<{
  api?: CompanyApi
  admin?: CompanyAdminApi
  locks?: EditLocksApi
}>()

const api = props.api ?? companyApi
const admin = props.admin ?? companyAdminApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const lock = useServerEditLock({ locks: props.locks ?? editLocks })

const TAB_NAMES: Tab[] = ['general', 'members', 'invitations', 'branding']

const options = ref<CompanySetupOptions | null>(null)
const settings = ref<CompanySettings | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const fieldErrors = ref<Record<string, string[]>>({})
const tab = ref<Tab>(tabFromRoute())

const members = ref<CompanyMember[]>([])
const invitations = ref<CompanyInvitation[]>([])
const branding = ref<CompanyBranding | null>(null)
const adminLoading = ref(false)
const adminError = ref('')
const adminStatus = ref('')
const adminFieldErrors = ref<Record<string, string[]>>({})
const editingMemberId = ref('')
const editRole = ref<CompanyRole>('accountant')
const editSections = ref<CompanySection[]>([])
const confirmingRemoval = ref('')
const deleteName = ref('')
const deleteError = ref('')
const deleting = ref(false)
const logoPreviews = reactive<Record<BrandingLogoKind, string>>({ logo: '', document_logo: '' })

const detailKeys = ['legal_name', 'phone', 'email', 'website', 'address_line1', 'address_city'] as const
const detailLabels = { legal_name: 'Legal name', phone: 'Phone', email: 'Email', website: 'Website', address_line1: 'Street address', address_city: 'City' }

const form = reactive({
  name: '',
  region: '',
  currencyCode: 'USD',
  fiscalMonth: 1,
  timezone: '',
  basis: 'accrual' as AccountingBasis,
  lockDate: '',
  lockMode: 'block',
  warnDate: '',
  autoApplyCustomerCredits: false,
  warnDuplicateBillNo: true,
  requireTwoFactor: false,
  chequeOffsetX: null as number | null,
  chequeOffsetY: null as number | null,
  details: { legal_name: '', phone: '', email: '', website: '', address_line1: '', address_city: '' },
  agenticWrites: false,
  organizationType: '',
  contributionMethod: '',
  employees: false,
  inventory: false,
  fixedAssets: false,
  payroll: true,
  estimates: false,
  salesOrders: false,
  purchaseOrders: false,
  recurringInvoices: false,
  recurringBills: false,
  classes: false,
  locations: false,
  budgets: false,
  membership: false,
  fundraising: false,
  funds: false,
})

const brandForm = reactive({
  brandName: '',
  brandInitials: '',
  brandTextColor: '#ffffff',
  brandBackgroundColor: '#18181b',
  documentLogoMaxHeight: 64,
})

const inviteForm = reactive({
  email: '',
  role: 'accountant' as CompanyRole,
  sections: [] as CompanySection[],
})

const editingMember = computed(() => members.value.find((member) => member.user_id === editingMemberId.value) ?? null)
const removingMember = computed(() => members.value.find((member) => member.user_id === confirmingRemoval.value) ?? null)

function invitationStatusLabel(status: string): string {
  return status.replace(/_/g, ' ').replace(/\b\w/g, (ch) => ch.toUpperCase())
}

function invitationStatusTone(status: string): 'warning' | 'positive' | 'danger' | 'neutral' {
  if (status === 'pending') return 'warning'
  if (status === 'accepted') return 'positive'
  if (status === 'revoked' || status === 'expired') return 'danger'
  return 'neutral'
}

const canWrite = computed(() => !lock.blocked.value && settings.value?.can_write !== false)
const canManageMembers = computed(() => company.value?.role === 'owner')

watch(
  () => route.query.tab,
  () => {
    const next = tabFromRoute()
    if (next !== tab.value) {
      tab.value = next
    }
  },
)

watch(tab, (value) => {
  void loadTab(value)
})

function tabFromRoute(): Tab {
  const raw = typeof route.query.tab === 'string' ? route.query.tab : ''
  return (TAB_NAMES as string[]).includes(raw) ? (raw as Tab) : 'general'
}

function selectTab(next: Tab): void {
  if (tab.value === next) {
    void loadTab(next)
    return
  }
  tab.value = next
  if (next === 'general') {
    const query = { ...route.query }
    delete query.tab
    void router.replace({ query })
    return
  }
  void router.replace({ query: { ...route.query, tab: next } })
}

function errorFor(field: string): string {
  return fieldErrors.value[field]?.[0] ?? ''
}

function isStepUpRequired(err: unknown): boolean {
  if (!(err instanceof CompanyApiError) || err.status !== 403) return false
  const payload = err.payload as { code?: unknown } | null
  return payload?.code === 'recent_auth_required'
}

const draftKey = (): string => `lineledger:company-settings-draft:${slug.value}`

interface CompanySettingsDraft {
  form: typeof form
  brandForm: typeof brandForm
  inviteForm: typeof inviteForm
  tab: Tab
  editingMemberId: string
  editRole: CompanyRole
  editSections: CompanySection[]
  deleteName: string
  // Input is only restored over the settings it was typed against.
  updated: string
  savedAt: number
}

function persistDraft(): void {
  if (!slug.value) return
  try {
    const draft: CompanySettingsDraft = {
      form: JSON.parse(JSON.stringify(form)) as typeof form,
      brandForm: JSON.parse(JSON.stringify(brandForm)) as typeof brandForm,
      inviteForm: JSON.parse(JSON.stringify(inviteForm)) as typeof inviteForm,
      tab: tab.value,
      editingMemberId: editingMemberId.value,
      editRole: editRole.value,
      editSections: [...editSections.value],
      deleteName: deleteName.value,
      updated: settings.value?.updated ?? '',
      savedAt: Date.now(),
    }
    sessionStorage.setItem(draftKey(), JSON.stringify(draft))
  } catch {
    // Storage can be unavailable (private mode); the step-up still proceeds.
  }
}

function readDraft(): Partial<CompanySettingsDraft> | null {
  if (!slug.value) return null
  let raw = ''
  try {
    raw = sessionStorage.getItem(draftKey()) || ''
  } catch {
    return null
  }
  if (!raw) return null
  try {
    return JSON.parse(raw) as Partial<CompanySettingsDraft>
  } catch {
    return null
  }
}

function applyDraft(draft: Partial<CompanySettingsDraft> | null): boolean {
  if (!draft) return false
  if (draft.form) Object.assign(form, draft.form)
  if (draft.brandForm) Object.assign(brandForm, draft.brandForm)
  if (draft.inviteForm) Object.assign(inviteForm, draft.inviteForm)
  if (typeof draft.editingMemberId === 'string') editingMemberId.value = draft.editingMemberId
  if (draft.editRole) editRole.value = draft.editRole
  if (Array.isArray(draft.editSections)) editSections.value = [...draft.editSections]
  if (typeof draft.deleteName === 'string') deleteName.value = draft.deleteName
  return true
}

function clearDraft(): void {
  try {
    sessionStorage.removeItem(draftKey())
  } catch {
    // Nothing to clear.
  }
}

function redirectToStepUp(preserve = true): void {
  if (preserve) persistDraft()
  void router.replace({ name: 'two-factor-reconfirm', query: { from: route.fullPath } })
  statusText.value = ''
  errorText.value = ''
  adminError.value = ''
}

function adminErrorFor(field: string): string {
  return adminFieldErrors.value[field]?.[0] ?? ''
}

function roleLabel(role: CompanyRole): string {
  if (role === 'owner') return t('roleOwner')
  return companyRoles.find((item) => item.value === role)?.label ?? role
}

function sectionLabel(section: CompanySection): string {
  return companySections.find((item) => item.value === section)?.label ?? section
}

function memberSections(member: CompanyMember): string {
  return member.sections.map(sectionLabel).join(', ')
}

function applySettings(next: CompanySettings): void {
  settings.value = next
  form.name = next.name
  form.region = next.region
  form.currencyCode = next.currency_code
  form.fiscalMonth = next.fiscal_year_start_month
  form.timezone = next.timezone
  form.basis = next.accounting_basis
  form.lockDate = next.lock_date
  form.lockMode = next.lock_mode || 'block'
  form.warnDate = next.warn_date
  form.autoApplyCustomerCredits = next.auto_apply_customer_credits ?? false
  form.warnDuplicateBillNo = next.warn_duplicate_bill_no ?? true
  form.requireTwoFactor = next.require_two_factor ?? false
  form.chequeOffsetX = next.cheque_offset_x ?? null
  form.chequeOffsetY = next.cheque_offset_y ?? null
  for (const key of detailKeys) form.details[key] = next[key] ?? ''
  form.agenticWrites = next.agentic_writes ?? false
  form.organizationType = next.organization_type ?? ''
  form.contributionMethod = next.contribution_method ?? ''
  form.employees = next.features_employees ?? false
  form.inventory = next.features_inventory ?? false
  form.fixedAssets = next.features_fixed_assets ?? false
  form.payroll = next.features_payroll ?? true
  form.estimates = next.features_estimates ?? false
  form.salesOrders = next.features_sales_orders ?? false
  form.purchaseOrders = next.features_purchase_orders ?? false
  form.recurringInvoices = next.features_recurring_invoices ?? false
  form.recurringBills = next.features_recurring_bills ?? false
  form.classes = next.features_classes ?? false
  form.locations = next.features_locations ?? false
  form.budgets = next.features_budgets ?? false
  form.membership = next.features_membership ?? false
  form.fundraising = next.features_fundraising ?? false
  form.funds = next.features_funds ?? false
  brandForm.brandName = next.brand_name ?? brandForm.brandName
  brandForm.brandInitials = next.brand_initials ?? brandForm.brandInitials
  brandForm.brandTextColor = next.brand_text_color || '#ffffff'
  brandForm.brandBackgroundColor = next.brand_background_color || '#18181b'
  brandForm.documentLogoMaxHeight = next.document_logo_max_height ?? 64
}

function applyBranding(next: CompanyBranding, updated?: string): void {
  branding.value = next
  brandForm.brandName = next.brand_name
  brandForm.brandInitials = next.brand_initials
  brandForm.brandTextColor = next.brand_text_color || '#ffffff'
  brandForm.brandBackgroundColor = next.brand_background_color || '#18181b'
  brandForm.documentLogoMaxHeight = next.document_logo_max_height
  if (settings.value && updated) {
    settings.value.updated = updated
  }
  if (settings.value) {
    settings.value.brand_name = next.brand_name
    settings.value.brand_initials = next.brand_initials
    settings.value.brand_text_color = next.brand_text_color
    settings.value.brand_background_color = next.brand_background_color
    settings.value.document_logo_max_height = next.document_logo_max_height
  }
  void loadLogoPreview('logo')
  void loadLogoPreview('document_logo')
}

async function load(): Promise<void> {
  if (!slug.value) {
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    if (!options.value) {
      options.value = await api.setupOptions()
    }
    applySettings(await api.getSettings(slug.value))
    const draft = readDraft()
    if (draft?.tab && (TAB_NAMES as string[]).includes(draft.tab)) tab.value = draft.tab
    // A read-only member must not hold the lease an editor needs.
    if (settings.value?.can_write !== false) await lock.begin(slug.value, 'companies', settings.value?.id ?? '')
    await loadTab(tab.value)
    const fresh = draft?.updated === settings.value?.updated && Date.now() - (draft?.savedAt ?? 0) < 30 * 60 * 1000
    clearDraft()
    if (draft && !fresh) {
      errorText.value = t('companySettingsDraftStale')
    } else if (applyDraft(draft)) {
      statusText.value = t('companySettingsDraftRestored')
    }
  } catch (err) {
    if (isStepUpRequired(err)) {
      redirectToStepUp(false)
      return
    }
    settings.value = null
    await lock.release()
    loadError.value = err instanceof CompanyApiError ? t('companySettingsLoadFailed') : t('unexpected')
  } finally {
    loading.value = false
  }
}

async function loadTab(next: Tab): Promise<void> {
  if (!slug.value || !settings.value) {
    return
  }
  if (next === 'general') {
    return
  }
  adminLoading.value = true
  adminError.value = ''
  try {
    if (next === 'members') {
      members.value = await admin.listMembers(slug.value)
    } else if (next === 'invitations') {
      invitations.value = await admin.listInvitations(slug.value)
    } else {
      const result = await admin.getBranding(slug.value)
      applyBranding(result.branding, result.updated)
      settings.value.updated = result.updated
    }
  } catch (err) {
    if (isStepUpRequired(err)) {
      redirectToStepUp()
      return
    }
    adminError.value = err instanceof CompanyApiError ? err.message : t('unexpected')
  } finally {
    adminLoading.value = false
  }
}

async function restartOnboarding(): Promise<void> {
  if (!settings.value || busy.value || !canWrite.value) return
  const companySlug = slug.value
  busy.value = true
  statusText.value = ''
  errorText.value = ''
  try {
    const result = await api.restartOnboarding(companySlug, settings.value.updated, lock.credentials.value)
    if (slug.value === companySlug && settings.value) {
      settings.value = { ...settings.value, updated: result.updated }
      statusText.value = 'Getting-started tips will show on the dashboard.'
    }
  } catch (err) {
    if (isStepUpRequired(err)) redirectToStepUp()
    else handleCompanyError(err)
  } finally {
    busy.value = false
  }
}

async function save(): Promise<void> {
  if (!settings.value || !canWrite.value) {
    return
  }
  errorText.value = ''
  statusText.value = ''
  fieldErrors.value = {}
  if (!form.name.trim()) {
    fieldErrors.value.name = [t('companySettingsNameRequired')]
    return
  }
  busy.value = true
  try {
    const saved = await api.updateSettings(
      slug.value,
      {
        name: form.name.trim(),
        region: form.region,
        currency_code: form.currencyCode,
        fiscal_year_start_month: form.fiscalMonth,
        timezone: form.timezone,
        accounting_basis: form.basis,
        lock_date: form.lockDate,
        lock_mode: form.lockMode,
        warn_date: form.warnDate,
        ...(form.autoApplyCustomerCredits !== (settings.value?.auto_apply_customer_credits ?? false) ? { auto_apply_customer_credits: form.autoApplyCustomerCredits } : {}),
        ...(form.warnDuplicateBillNo !== (settings.value?.warn_duplicate_bill_no ?? true) ? { warn_duplicate_bill_no: form.warnDuplicateBillNo } : {}),
        ...(form.requireTwoFactor !== (settings.value?.require_two_factor ?? false) ? { require_two_factor: form.requireTwoFactor } : {}),
        ...(form.chequeOffsetX !== (settings.value?.cheque_offset_x ?? null) ? { cheque_offset_x: form.chequeOffsetX } : {}),
        ...(form.chequeOffsetY !== (settings.value?.cheque_offset_y ?? null) ? { cheque_offset_y: form.chequeOffsetY } : {}),
        ...Object.fromEntries(detailKeys.filter((key) => form.details[key] !== (settings.value?.[key] ?? '')).map((key) => [key, form.details[key]])),
        ...(form.agenticWrites !== (settings.value.agentic_writes ?? false) ? { agentic_writes: form.agenticWrites } : {}),
        ...(form.organizationType !== (settings.value.organization_type ?? '') ? { organization_type: form.organizationType } : {}),
        ...(form.contributionMethod !== (settings.value.contribution_method ?? '') ? { contribution_method: form.contributionMethod } : {}),
        ...(form.employees !== (settings.value.features_employees ?? false) ? { features_employees: form.employees } : {}),
        ...(form.inventory !== (settings.value.features_inventory ?? false) ? { features_inventory: form.inventory } : {}),
        ...(form.fixedAssets !== (settings.value.features_fixed_assets ?? false) ? { features_fixed_assets: form.fixedAssets } : {}),
        ...(form.payroll !== (settings.value.features_payroll ?? true) ? { features_payroll: form.payroll } : {}),
        ...(form.estimates !== (settings.value.features_estimates ?? false) ? { features_estimates: form.estimates } : {}),
        ...(form.salesOrders !== (settings.value.features_sales_orders ?? false) ? { features_sales_orders: form.salesOrders } : {}),
        ...(form.purchaseOrders !== (settings.value.features_purchase_orders ?? false) ? { features_purchase_orders: form.purchaseOrders } : {}),
        ...(form.recurringInvoices !== (settings.value.features_recurring_invoices ?? false) ? { features_recurring_invoices: form.recurringInvoices } : {}),
        ...(form.recurringBills !== (settings.value.features_recurring_bills ?? false) ? { features_recurring_bills: form.recurringBills } : {}),
        ...(form.classes !== (settings.value.features_classes ?? false) ? { features_classes: form.classes } : {}),
        ...(form.locations !== (settings.value.features_locations ?? false) ? { features_locations: form.locations } : {}),
        ...(form.budgets !== (settings.value.features_budgets ?? false) ? { features_budgets: form.budgets } : {}),
        ...(form.membership !== (settings.value.features_membership ?? false) ? { features_membership: form.membership } : {}),
        ...(form.fundraising !== (settings.value.features_fundraising ?? false) ? { features_fundraising: form.fundraising } : {}),
        ...(form.funds !== (settings.value.features_funds ?? false) ? { features_funds: form.funds } : {}),
        expected_updated: settings.value.updated,
      },
      lock.credentials.value,
    )
    applySettings(saved)
    clearDraft()
    clearCompanyFeaturesCache()
    statusText.value = t('companySettingsSaved')
    if (saved.slug !== slug.value) {
      await router.replace({
        name: 'settings-company',
        params: { company: saved.slug },
        query: route.query,
      })
    }
  } catch (err) {
    if (isStepUpRequired(err)) redirectToStepUp()
    else handleCompanyError(err)
  } finally {
    busy.value = false
  }
}

function handleCompanyError(err: unknown): void {
  if (err instanceof CompanyApiError && err.status === 422) {
    fieldErrors.value = err.fields
    errorText.value = t('companySettingsInvalid')
  } else if (err instanceof CompanyApiError && err.status === 409) {
    errorText.value = t('companySettingsChanged')
    void load()
  } else if (err instanceof CompanyApiError && err.status === 423) {
    errorText.value = t('companySettingsLocked')
    void lock.begin(slug.value, 'companies', settings.value?.id ?? '')
  } else {
    errorText.value = t('companySettingsSaveFailed')
  }
}

async function takeOver(): Promise<void> {
  if (!settings.value) {
    return
  }
  const claimed = await lock.takeOver(slug.value, 'companies', settings.value.id)
  if (claimed) {
    errorText.value = ''
  }
}

function handleAdminError(err: unknown, fallback: string): void {
  adminFieldErrors.value = {}
  if (isStepUpRequired(err)) {
    redirectToStepUp()
    return
  }
  if (err instanceof CompanyApiError) {
    adminError.value = err.status === 422 ? t('companySettingsInvalid') : err.message
    if (err.status === 422) {
      adminFieldErrors.value = err.fields
    }
    return
  }
  adminError.value = fallback
}

async function refreshMembers(): Promise<void> {
  if (!slug.value) return
  members.value = await admin.listMembers(slug.value)
}

function startEditMember(member: CompanyMember): void {
  adminError.value = ''
  editingMemberId.value = member.user_id
  editRole.value = member.role
  editSections.value = member.role === 'custom' ? [...member.custom_sections] : []
  confirmingRemoval.value = ''
}

function cancelEditMember(): void {
  editingMemberId.value = ''
}

function toggleEditSection(section: CompanySection): void {
  editSections.value = editSections.value.includes(section)
    ? editSections.value.filter((item) => item !== section)
    : [...editSections.value, section]
}

async function saveMember(member: CompanyMember): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  adminFieldErrors.value = {}
  try {
    await admin.updateMember(
      slug.value,
      member.user_id,
      {
        role: editRole.value,
        sections: editRole.value === 'custom' ? editSections.value : [],
      },
      lock.credentials.value,
    )
    editingMemberId.value = ''
    adminStatus.value = t('membersSaved')
    await refreshMembers()
  } catch (err) {
    handleAdminError(err, t('membersSaveFailed'))
  }
}

function askRemoveMember(member: CompanyMember): void {
  editingMemberId.value = ''
  confirmingRemoval.value = member.user_id
}

async function removeMember(member: CompanyMember): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  try {
    await admin.removeMember(slug.value, member.user_id, lock.credentials.value)
    confirmingRemoval.value = ''
    adminStatus.value = t('membersRemoved')
    await refreshMembers()
  } catch (err) {
    handleAdminError(err, t('membersRemoveFailed'))
  }
}

function toggleInviteSection(section: CompanySection): void {
  inviteForm.sections = inviteForm.sections.includes(section)
    ? inviteForm.sections.filter((item) => item !== section)
    : [...inviteForm.sections, section]
}

async function refreshInvitations(): Promise<void> {
  if (!slug.value) return
  invitations.value = await admin.listInvitations(slug.value)
}

async function createInvitation(): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  adminFieldErrors.value = {}
  try {
    const created = await admin.createInvitation(
      slug.value,
      {
        email: inviteForm.email.trim(),
        role: inviteForm.role,
        sections: inviteForm.role === 'custom' ? inviteForm.sections : [],
      },
      lock.credentials.value,
    )
    inviteForm.email = ''
    inviteForm.role = 'accountant'
    inviteForm.sections = []
    clearDraft()
    adminStatus.value = created.email_sent ? t('invitationsSent') : t('invitationsNotEmailed')
    await refreshInvitations()
  } catch (err) {
    handleAdminError(err, t('invitationsSendFailed'))
  }
}

async function resendInvitation(invitation: CompanyInvitation): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  try {
    const resent = await admin.resendInvitation(slug.value, invitation.id, lock.credentials.value)
    adminStatus.value = resent.email_sent ? t('invitationsResent') : t('invitationsNotEmailed')
    await refreshInvitations()
  } catch (err) {
    handleAdminError(err, t('invitationsSendFailed'))
  }
}

async function revokeInvitation(invitation: CompanyInvitation): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  try {
    await admin.revokeInvitation(slug.value, invitation.id, lock.credentials.value)
    adminStatus.value = t('invitationsRevoked')
    await refreshInvitations()
  } catch (err) {
    handleAdminError(err, t('invitationsRevokeFailed'))
  }
}

async function loadLogoPreview(kind: BrandingLogoKind): Promise<void> {
  const url = branding.value ? (kind === 'logo' ? branding.value.logo_url : branding.value.document_logo_url) : ''
  if (!url) {
    if (logoPreviews[kind]) {
      URL.revokeObjectURL?.(logoPreviews[kind])
    }
    logoPreviews[kind] = ''
    return
  }
  try {
    const blob = await admin.fetchBrandingLogo(slug.value, kind)
    if (logoPreviews[kind]) {
      URL.revokeObjectURL?.(logoPreviews[kind])
    }
    logoPreviews[kind] = typeof URL.createObjectURL === 'function' ? URL.createObjectURL(blob) : ''
  } catch {
    logoPreviews[kind] = ''
  }
}

async function saveBranding(): Promise<void> {
  if (!canWrite.value || !settings.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  adminFieldErrors.value = {}
  try {
    const result = await admin.updateBranding(
      slug.value,
      {
        brand_name: brandForm.brandName.trim(),
        brand_initials: brandForm.brandInitials.trim().toUpperCase(),
        brand_text_color: brandForm.brandTextColor.trim(),
        brand_background_color: brandForm.brandBackgroundColor.trim(),
        document_logo_max_height: brandForm.documentLogoMaxHeight,
        expected_updated: settings.value.updated,
      },
      lock.credentials.value,
    )
    applyBranding(result.branding, result.updated)
    clearDraft()
    adminStatus.value = t('brandingSaved')
  } catch (err) {
    handleAdminError(err, t('brandingSaveFailed'))
  }
}

async function uploadLogo(kind: BrandingLogoKind, event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file || !canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  try {
    const result = await admin.uploadBrandingLogo(slug.value, kind, file, lock.credentials.value)
    applyBranding(result.branding, result.updated)
    adminStatus.value = kind === 'logo' ? t('brandingLogoSaved') : t('brandingDocumentLogoSaved')
    input.value = ''
  } catch (err) {
    handleAdminError(err, t('brandingSaveFailed'))
    input.value = ''
  }
}

async function removeLogo(kind: BrandingLogoKind): Promise<void> {
  if (!canWrite.value) {
    return
  }
  adminError.value = ''
  adminStatus.value = ''
  try {
    const result = await admin.deleteBrandingLogo(slug.value, kind, lock.credentials.value)
    applyBranding(result.branding, result.updated)
    adminStatus.value = t('brandingLogoRemoved')
  } catch (err) {
    handleAdminError(err, t('brandingSaveFailed'))
  }
}

async function deleteCompany(): Promise<void> {
  if (!settings.value || deleting.value) return
  deleteError.value = ''
  deleting.value = true
  try {
    await api.deleteCompany(settings.value.slug, deleteName.value)
    await router.push({ name: 'settings-companies' })
  } catch (err) {
    if (err instanceof CompanyApiError && err.status === 422) {
      deleteError.value = Object.values(err.fields)[0]?.[0] ?? t('settingsDeleteCompanyMismatch')
    } else if (err instanceof CompanyApiError && err.status === 403) {
      redirectToStepUp()
    } else {
      deleteError.value = t('settingsCompanyDeleteFailed')
    }
  } finally {
    deleting.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <div class="mx-auto max-w-5xl">
      <h2 class="text-base font-semibold">{{ t('companySettingsTitle') }}</h2>
      <p class="mt-2 text-sm text-muted-foreground">
        {{ t('companySettingsIntro', { company: company?.name ?? slug }) }}
      </p>
      <RouterLink
        v-if="settings"
        :to="{ name: 'settings-invoices', params: { company: settings.slug } }"
        class="mt-2 inline-block text-sm underline"
        data-testid="invoice-settings-link"
      >
        {{ t('invoiceSettingsTitle') }}
      </RouterLink>

      <RouterLink
        v-if="settings && company?.role === 'owner'"
        :to="`/${settings.slug}/settings/backup-and-export`"
        class="ml-4 mt-2 inline-block text-sm underline"
      >
        {{ t('settingsBackupTitle') }}
      </RouterLink>

      <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
      <Notice v-if="errorText" class="mt-4" kind="error" :message="errorText" />
      <Notice v-if="statusText" class="mt-4" kind="status" :message="statusText" />

      <p v-if="lock.blocked.value" class="mt-4 rounded-md border border-destructive px-3 py-2 text-sm" data-testid="settings-locked">
        {{ lock.message.value || t('companySettingsLocked') }}
        <button type="button" class="ml-2 underline" data-testid="settings-takeover" @click="takeOver">
          {{ t('companySettingsTakeOver') }}
        </button>
      </p>

      <nav class="mt-6 flex flex-wrap gap-1 border-b border-border" role="tablist">
        <button
          v-for="name in TAB_NAMES"
          :key="name"
          type="button"
          role="tab"
          :aria-selected="tab === name"
          :data-testid="'tab-' + name"
          class="ui-tab"
          :class="tab === name ? 'ui-tab-active' : ''"
          @click="selectTab(name)"
        >
          {{ t(name === 'general' ? 'companySettingsTabGeneral' : name === 'members' ? 'companySettingsTabMembers' : name === 'invitations' ? 'companySettingsTabInvitations' : 'companySettingsTabBranding') }}
        </button>
      </nav>

      <form
        v-if="tab === 'general' && settings && options"
        class="mt-6 space-y-4"
        data-testid="company-settings-form"
        @submit.prevent="save"
      >
        <label class="block text-sm">
          {{ t('companySettingsName') }}
          <input v-model="form.name" data-testid="settings-name" class="ui-field mt-1 block" type="text" maxlength="255" />
          <span v-if="errorFor('name')" class="mt-1 block text-sm text-destructive">{{ errorFor('name') }}</span>
        </label>

        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">
            {{ t('companySettingsCountry') }}
            <input class="mt-1 block w-full rounded-md border border-border bg-muted px-3 py-2" type="text" :value="settings.country === 'US' ? 'United States' : settings.country" readonly />
          </label>
          <label class="block text-sm">
            {{ t('companySettingsState') }}
            <select v-model="form.region" data-testid="settings-region" class="ui-field mt-1 block">
              <option value="">{{ t('companySetupSelectState') }}</option>
              <option v-for="region in options.regions" :key="region.code" :value="region.code">{{ region.name }}</option>
            </select>
            <span v-if="errorFor('region')" class="mt-1 block text-sm text-destructive">{{ errorFor('region') }}</span>
          </label>
        </div>

        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">
            {{ t('companySettingsCurrency') }}
            <select v-model="form.currencyCode" data-testid="settings-currency" class="ui-field mt-1 block">
              <option v-for="currency in options.currencies" :key="currency.code" :value="currency.code">{{ currency.label }}</option>
            </select>
            <span v-if="errorFor('currency_code')" class="mt-1 block text-sm text-destructive">{{ errorFor('currency_code') }}</span>
          </label>
          <label class="block text-sm">
            {{ t('companySettingsFiscalMonth') }}
            <select v-model.number="form.fiscalMonth" data-testid="settings-fiscal-month" class="ui-field mt-1 block">
              <option v-for="month in options.fiscal_year_start_months" :key="month.value" :value="Number(month.value)">{{ month.label }}</option>
            </select>
            <span v-if="errorFor('fiscal_year_start_month')" class="mt-1 block text-sm text-destructive">{{ errorFor('fiscal_year_start_month') }}</span>
          </label>
        </div>

        <label class="block text-sm">
          {{ t('companySettingsTimezone') }}
          <select v-model="form.timezone" data-testid="settings-timezone" class="ui-field mt-1 block">
            <option v-for="zone in options.timezones" :key="zone.value" :value="zone.value">{{ zone.label }}</option>
            <option v-if="!options.timezones.some((zone) => zone.value === form.timezone)" :value="form.timezone">{{ form.timezone }}</option>
          </select>
          <span v-if="errorFor('timezone')" class="mt-1 block text-sm text-destructive">{{ errorFor('timezone') }}</span>
        </label>

        <label class="block text-sm">
          {{ t('companySettingsBasis') }}
          <select v-model="form.basis" data-testid="settings-basis" class="ui-field mt-1 block">
            <option v-for="basis in options.accounting_bases" :key="basis.value" :value="basis.value">{{ basis.label }}</option>
          </select>
          <span v-if="errorFor('accounting_basis')" class="mt-1 block text-sm text-destructive">{{ errorFor('accounting_basis') }}</span>
        </label>

        <fieldset class="space-y-3 rounded-lg border border-border bg-card px-4 py-3">
          <legend class="px-1 text-sm font-medium">{{ t('companySettingsLockDates') }}</legend>
          <p class="text-xs text-muted-foreground">{{ t('companySettingsLockDatesHint') }}</p>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="block text-sm">
              {{ t('companySettingsChequeOffsetX') }}
              <input v-model.number="form.chequeOffsetX" data-testid="settings-cheque-offset-x" class="ui-field mt-1 block" type="number" step="0.5" min="-999" max="999" />
              <span v-if="errorFor('cheque_offset_x')" class="mt-1 block text-sm text-destructive">{{ errorFor('cheque_offset_x') }}</span>
            </label>
            <label class="block text-sm">
              {{ t('companySettingsChequeOffsetY') }}
              <input v-model.number="form.chequeOffsetY" data-testid="settings-cheque-offset-y" class="ui-field mt-1 block" type="number" step="0.5" min="-999" max="999" />
              <span v-if="errorFor('cheque_offset_y')" class="mt-1 block text-sm text-destructive">{{ errorFor('cheque_offset_y') }}</span>
            </label>
          </div>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="block text-sm">
              {{ t('companySettingsLockDate') }}
              <input v-model="form.lockDate" data-testid="settings-lock-date" class="ui-field mt-1 block" type="date" />
              <span v-if="errorFor('lock_date')" class="mt-1 block text-sm text-destructive">{{ errorFor('lock_date') }}</span>
            </label>
            <label class="block text-sm">
              {{ t('companySettingsLockMode') }}
              <select v-model="form.lockMode" data-testid="settings-lock-mode" class="ui-field mt-1 block">
                <option value="block">{{ t('companySettingsLockModeBlock') }}</option>
                <option value="warn">{{ t('companySettingsLockModeWarn') }}</option>
              </select>
              <span v-if="errorFor('lock_mode')" class="mt-1 block text-sm text-destructive">{{ errorFor('lock_mode') }}</span>
            </label>
            <label class="block text-sm">
              {{ t('companySettingsWarnDate') }}
              <input v-model="form.warnDate" data-testid="settings-warn-date" class="ui-field mt-1 block" type="date" />
              <span v-if="errorFor('warn_date')" class="mt-1 block text-sm text-destructive">{{ errorFor('warn_date') }}</span>
            </label>
          </div>
        </fieldset>

        <fieldset class="rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <legend class="px-1 font-medium">Company details</legend>
          <p class="text-muted-foreground">Invoice settings choose which of these print on your documents.</p>
          <div class="mt-2 grid gap-3 sm:grid-cols-2">
            <label v-for="key in detailKeys" :key="key" class="block">{{ detailLabels[key] }}
              <input v-model="form.details[key]" :data-testid="'settings-' + key" class="ui-field mt-1 block" />
              <span v-if="errorFor(key)" class="mt-1 block text-destructive">{{ errorFor(key) }}</span>
            </label>
          </div>
        </fieldset>

        <fieldset class="space-y-2 rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <legend class="px-1 font-medium">Organization and modules</legend>
          <label class="block">Organization type
            <select v-model="form.organizationType" data-testid="settings-organization-type" :disabled="!!settings.organization_type"
              class="ui-field mt-1 block">
              <option v-if="!settings.organization_type" value="">Not specified</option>
              <option value="sole_proprietorship">Sole proprietorship</option>
              <option value="partnership">Partnership</option>
              <option value="corporation">Corporation</option>
              <option value="club">Club / Association</option>
              <option value="non_profit">Non-profit</option>
              <option v-if="settings.organization_type === 'charity'" value="charity">Charity</option>
              <option value="other">Other / None</option>
            </select>
          </label>
          <p class="text-muted-foreground">The organization type is set once and cannot be changed.</p>
          <span v-if="errorFor('organization_type')" class="block text-destructive">{{ errorFor('organization_type') }}</span>
          <p class="pt-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">Features</p>
          <p class="text-muted-foreground">Turn modules on or off. Disabled modules are hidden from the navigation.</p>
          <label v-if="settings.sections?.employees !== false" class="flex items-center gap-2">
            <input v-model="form.employees" data-testid="settings-features-employees" type="checkbox" /> Employees — Track employees and reimbursements.
          </label>
          <label v-if="settings.sections?.inventory !== false" class="flex items-center gap-2">
            <input v-model="form.inventory" data-testid="settings-features-inventory" type="checkbox" /> Inventory — Track stock on hand and inventory adjustments.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.fixedAssets" data-testid="settings-features-fixed-assets" type="checkbox" /> Fixed assets — Track capital assets and depreciation.
          </label>
          <label class="flex items-center gap-2 text-sm">
            <input v-model="form.payroll" data-testid="settings-features-payroll" type="checkbox" /> Payroll — Track employees, pay runs and paid time off.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.estimates" data-testid="settings-features-estimates" type="checkbox" /> Estimates — Send customer estimates and convert them to invoices.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.salesOrders" data-testid="settings-features-sales-orders" type="checkbox" /> Sales orders — Track customer sales orders and fulfill them with invoices.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.purchaseOrders" data-testid="settings-features-purchase-orders" type="checkbox" /> Purchase orders — Track vendor purchase orders and receive them with bills.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.recurringInvoices" data-testid="settings-features-recurring-invoices" type="checkbox" /> Recurring invoices — Schedule recurring customer invoices.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.recurringBills" data-testid="settings-features-recurring-bills" type="checkbox" /> Recurring bills — Schedule recurring vendor bills.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.classes" data-testid="settings-features-classes" type="checkbox" /> Classes — Tag transaction lines with a class to slice reports by segment.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.locations" data-testid="settings-features-locations" type="checkbox" /> Locations — Tag transaction lines with a location to slice reports by site.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.budgets" data-testid="settings-features-budgets" type="checkbox" /> Budgets — Plan account-level budgets and compare them against actuals.
          </label>
          <label class="flex items-center gap-2">
            <input v-model="form.membership" data-testid="settings-features-membership" type="checkbox" /> Membership
          </label>
          <label v-if="settings.sections?.fundraising !== false" class="flex items-center gap-2">
            <input v-model="form.fundraising" data-testid="settings-features-fundraising" type="checkbox" /> Donations &amp; grants
          </label>
          <template v-if="['club', 'non_profit', 'charity'].includes(settings.organization_type ?? '')">
            <label class="block">Contribution accounting method
              <select v-model="form.contributionMethod" data-testid="settings-contribution-method"
                class="ui-field mt-1 block">
                <option value="">Not specified</option>
                <option value="deferral">Deferral method</option>
                <option value="restricted_fund">Restricted fund method</option>
              </select>
            </label>
            <label v-if="form.contributionMethod === 'restricted_fund'" class="flex items-center gap-2">
              <input v-model="form.funds" data-testid="settings-features-funds" type="checkbox" /> Fund accounting
            </label>
            <p class="text-muted-foreground">Changing the method only affects new entries. It never reclassifies existing ones.</p>
          </template>
        </fieldset>

        <fieldset class="rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <legend class="px-1 font-medium">Automation and access</legend>
          <label class="flex items-center gap-2">
            <input v-model="form.autoApplyCustomerCredits" data-testid="settings-auto-apply-customer-credits" type="checkbox" />
            Apply customer credits automatically when an invoice is posted
          </label>
          <label class="mt-2 flex items-center gap-2">
            <input v-model="form.warnDuplicateBillNo" data-testid="settings-warn-duplicate-bill-no" type="checkbox" />
            Warn when a vendor reference number is already used by another bill
          </label>
          <label class="mt-2 flex items-center gap-2">
            <input v-model="form.requireTwoFactor" data-testid="settings-require-two-factor" type="checkbox" />
            Require two-factor authentication for owners and admins
          </label>
          <span v-if="errorFor('auto_apply_customer_credits')" class="mt-1 block text-destructive">{{ errorFor('auto_apply_customer_credits') }}</span>
          <span v-if="errorFor('warn_duplicate_bill_no')" class="mt-1 block text-destructive">{{ errorFor('warn_duplicate_bill_no') }}</span>
          <span v-if="errorFor('require_two_factor')" class="mt-1 block text-destructive">{{ errorFor('require_two_factor') }}</span>
        </fieldset>

        <div class="flex items-start justify-between gap-4 rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <div>
            <h2 class="font-medium">Getting-started tips</h2>
            <p class="mt-1 text-muted-foreground">Restart the dashboard tour from the first tip.</p>
          </div>
          <button
            type="button"
            class="ui-button ui-button-outline ui-button-sm shrink-0"
            data-testid="company-show-onboarding-tips"
            :disabled="busy || !canWrite"
            @click="restartOnboarding"
          >
            Show tips
          </button>
        </div>

        <fieldset class="rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <legend class="px-1 font-medium">AI assistant writes</legend>
          <label class="flex items-center gap-2">
            <input v-model="form.agenticWrites" type="checkbox" :disabled="company?.role !== 'owner' || (!settings.mcp_writes_available && !form.agenticWrites)" />
            Allow AI assistants to propose and confirm ledger entries
          </label>
          <p v-if="!settings.mcp_writes_available" class="mt-2 text-muted-foreground">The site operator has disabled assistant writes.</p>
          <span v-if="errorFor('agentic_writes')" class="mt-1 block text-destructive">{{ errorFor('agentic_writes') }}</span>
        </fieldset>

        <div class="rounded-lg border border-border bg-card px-4 py-3 text-sm">
          <p class="font-medium">{{ t('companySettingsCapabilities') }}</p>
          <ul class="mt-1 list-inside list-disc text-muted-foreground">
            <li v-for="(enabled, key) in settings.capabilities" :key="key">
              {{ key === 'form_1099' ? t('companySettingsForm1099') : key === 'vendor_1099_tracking' ? t('companySettingsVendor1099') : key }}
              — {{ enabled ? t('companySettingsEnabled') : t('companySettingsDisabled') }}
            </li>
          </ul>
        </div>

        <div class="flex items-center justify-end gap-3 pt-2">
          <button
            type="submit"
            class="ui-button ui-button-primary"
            data-testid="settings-save"
            :disabled="busy || !canWrite"
          >
            {{ busy ? t('companySettingsSaving') : t('companySettingsSave') }}
          </button>
        </div>
      </form>

      <StripeSettings v-if="tab === 'general' && company?.role === 'owner'" :slug="slug" />

      <section v-if="tab === 'general' && company?.role === 'owner'" class="mt-8 max-w-2xl space-y-3 rounded-lg border border-destructive/40 bg-danger-bg/50 p-5" data-testid="delete-company-section">
        <h2 class="text-base font-semibold text-destructive">{{ t('settingsDeleteCompany') }}</h2>
        <p class="text-sm text-muted-foreground">{{ t('settingsDeleteCompanyWarning') }}</p>
        <Notice v-if="deleteError" kind="error" :message="deleteError" />
        <label class="grid gap-1 text-sm font-medium">
          <span>{{ t('settingsDeleteCompanyConfirm', { name: settings?.name ?? '' }) }}</span>
          <input v-model="deleteName" class="ui-field" data-testid="settings-delete-company-name" />
        </label>
        <button
          type="button"
          class="ui-button ui-button-danger"
          data-testid="settings-delete-company"
          :disabled="deleting || deleteName !== settings?.name"
          @click="deleteCompany"
        >
          {{ deleting ? t('working') : t('settingsDeleteCompany') }}
        </button>
      </section>

      <section v-if="tab === 'members'" class="mt-6 space-y-4" data-testid="members-tab">
        <Notice v-if="adminError" kind="error" :message="adminError" />
        <Notice v-if="adminStatus" kind="status" :message="adminStatus" />
        <h2 class="text-lg font-semibold">{{ t('membersTitle') }}</h2>
        <p class="text-sm text-muted-foreground">{{ t('membersIntro') }}</p>
        <p v-if="adminLoading" class="text-sm text-muted-foreground">{{ t('loading') }}</p>

        <div v-for="member in members" :key="member.user_id" class="ui-card px-4 py-3" :data-testid="'member-' + member.user_id">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <p class="font-medium">{{ member.name }}</p>
                <UiBadge :tone="member.is_owner ? 'purple' : 'neutral'">{{ roleLabel(member.role) }}</UiBadge>
              </div>
              <p class="text-xs text-muted-foreground">{{ member.email }}</p>
              <p class="mt-1 text-xs text-muted-foreground">{{ t('membersSections') }}: {{ memberSections(member) || '—' }}</p>
            </div>
            <div v-if="!member.is_owner && canManageMembers" class="flex gap-2">
              <button type="button" class="ui-button ui-button-outline ui-button-sm" :data-testid="'edit-member-' + member.user_id" @click="startEditMember(member)">
                {{ t('membersEdit') }}
              </button>
              <button type="button" class="ui-button ui-button-outline ui-button-sm text-destructive" :data-testid="'remove-member-' + member.user_id" @click="askRemoveMember(member)">
                {{ t('membersRemove') }}
              </button>
            </div>
            <span v-else-if="member.is_owner" class="text-xs text-muted-foreground">{{ t('membersOwnerLocked') }}</span>
          </div>
        </div>

        <UiModal :open="Boolean(editingMember)" :label="t('membersEdit')" class="max-w-lg" @close="cancelEditMember">
          <form v-if="editingMember" class="space-y-4 p-6" :data-testid="'member-form-' + editingMember.user_id" @submit.prevent="saveMember(editingMember)">
            <div>
              <h3 class="text-lg font-semibold">{{ t('membersEdit') }}</h3>
              <p class="mt-1 text-sm text-muted-foreground">{{ editingMember.name }} ({{ editingMember.email }})</p>
            </div>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('membersRole') }}</span>
              <select v-model="editRole" :data-testid="'member-role-' + editingMember.user_id" class="ui-field">
                <option v-for="role in companyRoles" :key="role.value" :value="role.value">{{ role.label }}</option>
              </select>
              <span v-if="adminErrorFor('role')" class="mt-1 block text-sm font-normal text-destructive">{{ adminErrorFor('role') }}</span>
            </label>
            <fieldset v-if="editRole === 'custom'" class="space-y-2">
              <legend class="text-sm font-medium">{{ t('membersSections') }}</legend>
              <div class="grid gap-2 sm:grid-cols-2">
                <label v-for="section in companySections" :key="section.value" class="inline-flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    :checked="editSections.includes(section.value)"
                    :data-testid="'member-section-' + editingMember.user_id + '-' + section.value"
                    @change="toggleEditSection(section.value)"
                  />
                  {{ section.label }}
                </label>
              </div>
              <span v-if="adminErrorFor('sections')" class="mt-1 block text-sm text-destructive">{{ adminErrorFor('sections') }}</span>
            </fieldset>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="ui-button ui-button-ghost" data-testid="member-edit-cancel" @click="cancelEditMember">
                {{ t('cancel') }}
              </button>
              <button type="submit" class="ui-button ui-button-primary" :data-testid="'save-member-' + editingMember.user_id">
                {{ t('membersSave') }}
              </button>
            </div>
          </form>
        </UiModal>

        <UiModal :open="Boolean(removingMember)" :label="t('membersRemove')" class="max-w-md" @close="confirmingRemoval = ''">
          <div v-if="removingMember" class="space-y-4 p-6 text-sm" :data-testid="'remove-confirm-' + removingMember.user_id">
            <h3 class="text-lg font-semibold">{{ t('membersRemove') }}</h3>
            <p class="text-muted-foreground">{{ t('membersRemoveConfirm', { name: removingMember.name }) }}</p>
            <div class="flex justify-end gap-2 pt-2">
              <button type="button" class="ui-button ui-button-ghost" data-testid="member-remove-cancel" @click="confirmingRemoval = ''">
                {{ t('cancel') }}
              </button>
              <button type="button" class="ui-button ui-button-danger" :data-testid="'confirm-remove-' + removingMember.user_id" @click="removeMember(removingMember)">
                {{ t('membersRemove') }}
              </button>
            </div>
          </div>
        </UiModal>
      </section>

      <section v-if="tab === 'invitations'" class="mt-6 space-y-4" data-testid="invitations-tab">
        <Notice v-if="adminError" kind="error" :message="adminError" />
        <Notice v-if="adminStatus" kind="status" :message="adminStatus" />
        <h2 class="text-lg font-semibold">{{ t('invitationsTitle') }}</h2>
        <p class="text-sm text-muted-foreground">{{ t('invitationsIntro') }}</p>

        <form class="ui-card space-y-3 p-4" data-testid="invitation-form" @submit.prevent="createInvitation">
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('invitationsEmail') }}</span>
            <input v-model="inviteForm.email" type="email" required data-testid="invite-email" class="ui-field" />
            <span v-if="adminErrorFor('email')" class="mt-1 block text-sm font-normal text-destructive">{{ adminErrorFor('email') }}</span>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('membersRole') }}</span>
            <select v-model="inviteForm.role" data-testid="invite-role" class="ui-field">
              <option v-for="role in companyRoles" :key="role.value" :value="role.value">{{ role.label }}</option>
            </select>
          </label>
          <fieldset v-if="inviteForm.role === 'custom'" class="space-y-2">
            <legend class="text-sm font-medium">{{ t('membersSections') }}</legend>
            <label v-for="section in companySections" :key="section.value" class="mr-4 inline-flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                :checked="inviteForm.sections.includes(section.value)"
                :data-testid="'invite-section-' + section.value"
                @change="toggleInviteSection(section.value)"
              />
              {{ section.label }}
            </label>
            <span v-if="adminErrorFor('sections')" class="mt-1 block text-sm text-destructive">{{ adminErrorFor('sections') }}</span>
          </fieldset>
          <button type="submit" class="ui-button ui-button-primary ui-button-sm" :disabled="!canWrite" data-testid="invite-submit">
            {{ t('invitationsSend') }}
          </button>
        </form>

        <p v-if="adminLoading" class="text-sm text-muted-foreground">{{ t('loading') }}</p>
        <div v-for="invitation in invitations" :key="invitation.id" class="ui-card px-4 py-3" :data-testid="'invitation-' + invitation.id">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
              <div class="flex flex-wrap items-center gap-2">
                <p class="font-medium">{{ invitation.email }}</p>
                <UiBadge :tone="invitationStatusTone(invitation.status)">{{ invitationStatusLabel(invitation.status) }}</UiBadge>
              </div>
              <p class="mt-0.5 text-sm text-muted-foreground">{{ t('membersRole') }}: {{ roleLabel(invitation.role) }}</p>
              <p class="text-xs text-muted-foreground">{{ t('invitationsExpires') }}: {{ formatShortUSDate(invitation.expires_at) }}</p>
            </div>
            <div v-if="canWrite" class="flex gap-2">
              <button type="button" class="ui-button ui-button-outline ui-button-sm" :data-testid="'resend-invitation-' + invitation.id" @click="resendInvitation(invitation)">
                {{ t('invitationsResend') }}
              </button>
              <button type="button" class="ui-button ui-button-outline ui-button-sm text-destructive" :data-testid="'revoke-invitation-' + invitation.id" @click="revokeInvitation(invitation)">
                {{ t('invitationsRevoke') }}
              </button>
            </div>
          </div>
        </div>
      </section>

      <section v-if="tab === 'branding'" class="mt-6 space-y-4" data-testid="branding-tab">
        <Notice v-if="adminError" kind="error" :message="adminError" />
        <Notice v-if="adminStatus" kind="status" :message="adminStatus" />
        <h2 class="text-lg font-semibold">{{ t('brandingTitle') }}</h2>
        <p class="text-sm text-muted-foreground">{{ t('brandingIntro') }}</p>

        <div class="ui-card flex items-center gap-3 px-4 py-3">
          <span
            class="flex h-12 w-12 items-center justify-center rounded-md text-lg font-semibold"
            :style="{ backgroundColor: brandForm.brandBackgroundColor, color: brandForm.brandTextColor }"
            data-testid="branding-preview"
          >
            {{ brandForm.brandInitials || 'JT' }}
          </span>
          <span class="text-sm font-medium">{{ brandForm.brandName || settings?.name }}</span>
        </div>

        <form class="ui-card space-y-3 p-4" data-testid="branding-form" @submit.prevent="saveBranding">
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('brandingName') }}</span>
            <input v-model="brandForm.brandName" data-testid="branding-name" class="ui-field" maxlength="255" />
            <span v-if="adminErrorFor('brand_name')" class="mt-1 block text-sm font-normal text-destructive">{{ adminErrorFor('brand_name') }}</span>
          </label>
          <div class="grid gap-3 sm:grid-cols-3">
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('brandingInitials') }}</span>
              <input v-model="brandForm.brandInitials" data-testid="branding-initials" class="ui-field" maxlength="4" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('brandingTextColor') }}</span>
              <input v-model="brandForm.brandTextColor" type="color" data-testid="branding-text-color" class="block h-10 w-full rounded-md border border-border bg-card" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('brandingBackgroundColor') }}</span>
              <input v-model="brandForm.brandBackgroundColor" type="color" data-testid="branding-background-color" class="block h-10 w-full rounded-md border border-border bg-card" />
            </label>
          </div>
          <span v-if="adminErrorFor('brand_initials')" class="block text-sm text-destructive">{{ adminErrorFor('brand_initials') }}</span>
          <span v-if="adminErrorFor('brand_text_color')" class="block text-sm text-destructive">{{ adminErrorFor('brand_text_color') }}</span>
          <span v-if="adminErrorFor('brand_background_color')" class="block text-sm text-destructive">{{ adminErrorFor('brand_background_color') }}</span>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('brandingDocumentHeight') }}</span>
            <input v-model.number="brandForm.documentLogoMaxHeight" type="number" min="24" max="160" data-testid="branding-document-height" class="ui-field w-32" />
          </label>
          <button type="submit" class="ui-button ui-button-primary ui-button-sm" :disabled="!canWrite" data-testid="branding-save">
            {{ t('brandingSave') }}
          </button>
        </form>

        <div class="grid gap-4 sm:grid-cols-2">
          <div class="rounded-lg border border-border bg-card px-4 py-3">
            <p class="text-sm font-medium">{{ t('brandingLogo') }}</p>
            <img v-if="logoPreviews.logo" :src="logoPreviews.logo" alt="" class="mt-2 max-h-24" data-testid="branding-logo-preview" />
            <p v-else class="mt-2 text-xs text-muted-foreground">{{ t('brandingNoLogo') }}</p>
            <input
              type="file"
              accept="image/png,image/jpeg,image/webp"
              class="mt-2 block text-sm"
              data-testid="branding-logo-file"
              @change="uploadLogo('logo', $event)"
            />
            <button v-if="branding?.logo_url" type="button" class="mt-2 text-sm text-destructive underline" :disabled="!canWrite" @click="removeLogo('logo')">
              {{ t('brandingRemoveLogo') }}
            </button>
          </div>
          <div class="rounded-lg border border-border bg-card px-4 py-3">
            <p class="text-sm font-medium">{{ t('brandingDocumentLogo') }}</p>
            <img v-if="logoPreviews.document_logo" :src="logoPreviews.document_logo" alt="" class="mt-2 max-h-24" data-testid="branding-document-logo-preview" />
            <p v-else class="mt-2 text-xs text-muted-foreground">{{ t('brandingNoLogo') }}</p>
            <input
              type="file"
              accept="image/png,image/jpeg,image/webp"
              class="mt-2 block text-sm"
              data-testid="branding-document-logo-file"
              @change="uploadLogo('document_logo', $event)"
            />
            <p class="mt-2 text-xs text-muted-foreground">{{ t('brandingDocumentLogoHint') }}</p>
            <button v-if="branding?.document_logo_url" type="button" class="mt-2 text-sm text-destructive underline" :disabled="!canWrite" @click="removeLogo('document_logo')">
              {{ t('brandingRemoveLogo') }}
            </button>
          </div>
        </div>
      </section>
    </div>
    </SettingsLayout>
  </AppShell>
</template>
