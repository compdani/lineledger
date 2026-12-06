import { listAll } from '@/listAll'
import { clientFor } from '@/auth/clients'
import type { CatalogSalesItem } from '@/documents/salesLineDefaults'

/**
 * Sales & AR (invoices, customer receipts) and Purchasing & AP (bills, bill
 * payments) document API plus the AR/AP aging report.
 *
 * Every request uses the active staff PocketBase bearer token and mirrors the
 * routes registered in internal/web/subledger_docs.go. Amounts are exact
 * integer cents on the wire and in this module; display formatting never
 * performs floating point accounting.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type DocumentStatus = 'draft' | 'posted' | 'partial' | 'paid' | 'voided' | (string & {})

export type DocumentAction = 'post' | 'void'

export type BillType = 'vendor' | 'employee_reimbursement'

export type AgingKind = 'receivable' | 'payable'

export interface InvoiceSummary {
  contact_email?: string
  id: number
  /** Native record id used for the staff edit lease. */
  record_id?: string
  /** Present on write results and when the list projection includes it. */
  contact_id?: number
  contact_name?: string
  invoice_no: string
  invoice_date: string
  due_date: string
  status: DocumentStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  amount_paid_cents: number
  reconciled_cents?: number
  balance_cents?: number
  customer_po?: string
  memo: string
  updated: string
}

export interface DocumentLineInput {
  account_id: number
  description: string
  service_date?: string
  quantity: string
  unit_price_cents: number
  line_tax_cents: number
  tax_override_cents?: number
  secondary_tax_override_cents?: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
  line_markup_cents?: number
  line_markup_pct?: string
}

export interface DocumentLineResult {
  id: number
  account_id: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  description: string
  service_date?: string
  quantity: string
  unit_price_cents: number
  line_subtotal_cents: number
  line_tax_cents: number
  secondary_tax_cents?: number
  tax_override_cents?: number
  secondary_tax_override_cents?: number
  line_total_cents: number
  line_order: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
  line_markup_cents?: number
  line_markup_pct?: string
}

export interface InvoiceWritePayload {
  contact_id: number
  new_contact_name?: string
  invoice_no?: string
  invoice_date: string
  due_date?: string
  terms_id?: number
  sales_rep_id?: number
  form_style_id?: number | null
  customer_po?: string
  ship_date?: string
  ship_via?: string
  fob?: string
  tracking_no?: string
  customer_message?: string
  currency_code?: string
  fx_rate?: string
  memo?: string
  document_discount_pct?: string
  document_discount_cents?: number
  lines: DocumentLineInput[]
}

export interface InvoicePaymentRequest {
  id: number
  label: string
  request_type: 'percent' | 'fixed'
  percent?: string
  amount_cents: number
  due_date?: string
  status: 'requested' | 'paid' | 'cancelled'
  sort_order: number
}

export interface InvoicePaymentRequestWrite {
  label: string
  type: 'percent' | 'fixed'
  percent?: string
  amount_cents?: number
  due_date?: string
}

export interface InvoicePaymentSchedule {
  requests: InvoicePaymentRequest[]
  next_due_amount_cents?: number
}

export interface InvoiceResult extends InvoiceSummary {
  contact_id: number
  sales_rep_id?: number
  sales_rep_name?: string
  terms_id?: number
  terms_name?: string
  customer_message?: string
  ship_date?: string
  ship_via?: string
  fob?: string
  tracking_no?: string
  document_discount_pct?: string
  document_discount_cents?: number
  form_style_id?: number
  journal_entry_id?: number
  lines: DocumentLineResult[]
  payments?: InvoicePaymentRow[]
  overpayments?: InvoiceOverpaymentRow[]
  payment_schedule?: InvoicePaymentSchedule
}

export interface InvoicePaymentRow {
  application_id: number
  receipt_id: number
  receipt_no: string
  receipt_date: string
  payment_method: string
  reference: string
  amount_cents: number
}

export interface InvoiceOverpaymentRow {
  receipt_id: number
  receipt_no: string
  receipt_date: string
  payment_method: string
  payment_method_id: number
  deposit_to_account_id: number
  stripe_source?: boolean
  reference: string
  amount_cents: number
  applied_cents: number
  refunded_cents: number
  remaining_cents: number
  refunds?: CustomerRefundRow[]
}

export interface InvoiceListResponse {
  items: InvoiceSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface CreditMemoSummary {
  id: number
  /** Native record id used for the staff edit lease. */
  record_id?: string
  contact_id?: number
  contact_name?: string
  credit_memo_no: string
  credit_memo_date: string
  status: DocumentStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  memo: string
  updated: string
}

export interface CreditMemoWritePayload {
  contact_id: number
  new_contact_name?: string
  credit_memo_no?: string
  credit_memo_date: string
  sales_rep_id?: number
  currency_code?: string
  fx_rate?: string
  memo?: string
  customer_message?: string
  lines: DocumentLineInput[]
}

export interface CreditMemoResult extends CreditMemoSummary {
  contact_id: number
  sales_rep_id?: number
  customer_message?: string
  sales_rep_name?: string
  refunded_cents?: number
  refunds?: CustomerRefundRow[]
  journal_entry_id?: number
  lines: DocumentLineResult[]
}

export interface CreditMemoListResponse {
  items: CreditMemoSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface SalesReceiptLineInput extends DocumentLineInput {
  service_date?: string
  line_discount_pct?: string
  line_discount_cents?: number
}

export interface SalesReceiptLine extends SalesReceiptLineInput, DocumentLineResult {
  secondary_tax_cents?: number
  account_label?: string
  tax_label?: string
  secondary_tax_label?: string
}

export interface SalesReceiptWritePayload {
  contact_id?: number
  new_contact_name?: string
  sales_receipt_no: string
  receipt_date: string
  deposit_to_account_id: number
  payment_method_id?: number
  reference: string
  memo: string
  post?: boolean
  expected_updated?: string
  lines: SalesReceiptLineInput[]
}

export interface SalesReceipt {
  deposit_account_name?: string
  id: number
  record_id: string
  contact_id?: number
  contact_name?: string
  sales_receipt_no: string
  receipt_date: string
  deposit_to_account_id: number
  payment_method_id?: number
  payment_method_name?: string
  reference: string
  memo: string
  status: DocumentStatus
  currency_code?: string
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  journal_entry_id?: number
  updated: string
  lines?: SalesReceiptLine[]
}

export interface DocumentLease {
  token: string
  version: string
}

interface SalesReceiptLease extends DocumentLease {}

export interface SalesReceiptOptions {
  today: string
  next_number: string
  accounts: { id: number; code: string; name: string; type: string; subtype: string; active: boolean }[]
  customers: { id: number; display_name: string; active: boolean; default_tax_code_id?: number }[]
  payment_methods: { id: number; name: string; is_active: boolean }[]
  tax_codes: { id: number; code: string; rate: string; is_active: boolean; applies_to?: string }[]
  items: (CatalogSalesItem & { active: boolean })[]
  bundle_components: { bundle_id: number; item_id: number; quantity: string }[]
  classes?: { id: number; name: string }[]
  locations?: { id: number; name: string }[]
  funds?: { id: number; name: string }[]
}

export interface SalesReceiptsApi {
  getSalesReceiptOptions(slug: string): Promise<SalesReceiptOptions>
  listSalesReceipts(slug: string, filters?: { q?: string; page?: number; per_page?: number }): Promise<{ items: SalesReceipt[]; meta?: { page: number; per_page: number; total: number; total_pages: number } }>
  getSalesReceipt(slug: string, id: number): Promise<SalesReceipt>
  createSalesReceipt(slug: string, payload: SalesReceiptWritePayload): Promise<SalesReceipt>
  updateSalesReceipt(slug: string, id: number, payload: SalesReceiptWritePayload, lease?: SalesReceiptLease): Promise<SalesReceipt>
  runSalesReceiptAction(slug: string, id: number, action: DocumentAction, lease?: SalesReceiptLease): Promise<SalesReceipt>
  deleteSalesReceipt(slug: string, id: number, lease?: SalesReceiptLease): Promise<void>
}

export interface ReceiptApplicationInput {
  invoice_id: number
  invoice_no?: string
  amount_cents: number
}

export interface CustomerReceiptWritePayload {
  contact_id: number
  new_contact_name?: string
  receipt_no?: string
  receipt_date: string
  deposit_to_account_id: number
  payment_method_id?: number
  currency_code?: string
  fx_rate?: string
  reference?: string
  amount_cents: number
  memo?: string
  applications: ReceiptApplicationInput[]
}

export interface CustomerReceiptResult {
  id: number
  record_id?: string
  contact_id: number
  contact_name?: string
  receipt_no: string
  receipt_date: string
  deposit_to_account_id: number
  payment_method_id?: number
  stripe_source?: boolean
  reference: string
  amount_cents: number
  refunded_cents?: number
  unapplied_cents?: number
  credit_memo_id?: number
  refunded_receipt_id?: number
  from_invoice_id?: number
  memo: string
  status: DocumentStatus
  journal_entry_id?: number
  applications: ReceiptApplicationInput[]
  refunds?: CustomerRefundRow[]
  payment_method?: string
  deposit_account_name?: string
  payment_method_name?: string
  updated: string
}

export interface CustomerRefundRow {
  kind: 'card' | 'cheque' | (string & {})
  id: number
  record_id?: string
  number: string
  date: string
  amount_cents: number
  status: string
}

export interface BillOptions {
  today: string
  payment_accounts: {
    id: number
    code: string
    name: string
    type: string
    subtype: string
    currency_code?: string
  }[]
  payment_methods: { id: number; name: string }[]
  company_currency_code: string
  warn_duplicate_bill_no?: boolean
}

export interface SalesDocumentOptions {
  today: string
  next_invoice_number?: string
  next_credit_memo_number?: string
  next_receipt_number?: string
  email_default_message?: string
  email_cc_self?: boolean
  company_currency_code: string
  customers: {
    id: number
    display_name: string
    active: boolean
    default_tax_code_id?: number
    default_terms_id?: number
    preferred_payment_method_id?: number
  }[]
  accounts: {
    id: number
    code: string
    name: string
    type: string
    subtype: string
    active: boolean
    default_tax_code_id?: number
  }[]
  items: {
    id: number
    name: string
    description: string
    sku: string
    active: boolean
    track_inventory: boolean
    income_account_id: number
    default_price_cents: number
    default_tax_code_id?: number
    default_secondary_tax_code_id?: number
  }[]
  tax_codes: {
    id: number
    code: string
    rate: string
    is_active: boolean
    applies_to: string
    agency?: string
  }[]
  terms: { id: number; name: string; days: number }[]
  sales_reps: { id: number; name: string }[]
  payment_methods: { id: number; name: string }[]
  deposit_accounts: {
    id: number
    code: string
    name: string
    type: string
    subtype: string
    active: boolean
    default_tax_code_id?: number
  }[]
  classes: { id: number; name: string }[]
  locations: { id: number; name: string }[]
  funds: { id: number; name: string }[]
  show_template?: boolean
  default_form_style_id?: number
  form_styles?: {
    id: number
    name: string
    layout: string
    show_logo: boolean
    accent_color?: string
    footer_message?: string
    is_default: boolean
  }[]
  invoice_templates?: {
    id: number
    record_id?: string
    name: string
    is_active: boolean
    lines: {
      id: number
      item_id?: number
      account_id?: number
      description: string
      quantity: string
      unit_price_cents: number
      line_discount_pct?: string
      line_markup_pct?: string
      tax_code_id?: number
      secondary_tax_code_id?: number
      class_id?: number
      location_id?: number
      line_order: number
    }[]
  }[]
}

export interface CustomerReceiptRefundPayload {
  method: 'card' | 'cheque'
  amount_cents: number
  refund_date: string
  deposit_to_account_id?: number
  bank_account_id?: number
  payment_method_id?: number
  reference?: string
  receipt_no?: string
  cheque_no?: string
  memo?: string
  refunded_receipt_id?: number
}

export interface CustomerRefundResult {
  kind: 'card' | 'cheque' | (string & {})
  receipt?: CustomerReceiptResult
  cheque_id?: number
  cheque_no?: string
}

export interface ReimbursementSummary {
  id: number
  record_id?: string
  contact_id?: number
  contact_name?: string
  bill_type?: string
  bill_no: string
  bill_date: string
  due_date: string
  status: DocumentStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  amount_paid_cents: number
  reconciled_cents?: number
  balance_cents?: number
  memo: string
  journal_entry_id?: number
  updated: string
}

export interface ReimbursementWritePayload {
  contact_id: number
  bill_no?: string
  bill_date: string
  due_date?: string
  memo?: string
  lines: DocumentLineInput[]
}

export interface ReimbursementResult extends ReimbursementSummary {
  contact_id: number
  lines: DocumentLineResult[]
}

export interface ReimbursementPaymentPayload {
  payment_date: string
  paid_from_account_id: number
  amount_cents: number
  payment_method_id?: number
  reference?: string
  memo?: string
}

export interface ReimbursementAccountOption {
  id: number
  code: string
  name: string
  type: string
  subtype: string
}

export interface ReimbursementOptions {
  today: string
  next_number: string
  company_currency_code: string
  can_pay?: boolean
  employees: { id: number; name: string }[]
  expense_accounts: ReimbursementAccountOption[]
  payment_accounts: ReimbursementAccountOption[]
  tax_codes: { id: number; code: string; rate: string; agency?: string; is_active: boolean; applies_to: string }[]
  payment_methods: { id: number; name: string }[]
}

export interface BillSummary {
  id: number
  /** Native record id used for the staff edit lease. */
  record_id?: string
  /** Present on write results and when the list projection includes it. */
  contact_id?: number
  contact_name?: string
  bill_type: BillType | (string & {})
  bill_no: string
  vendor_reference: string
  bill_date: string
  due_date: string
  status: DocumentStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  amount_paid_cents: number
  reconciled_cents?: number
  currency_code?: string
  memo: string
  updated: string
}

export interface BillWritePayload {
  contact_id: number
  new_contact_name?: string
  bill_type?: BillType
  bill_no?: string
  vendor_reference?: string
  bill_date: string
  due_date?: string
  memo?: string
  lines: DocumentLineInput[]
}

export interface BillResult extends BillSummary {
  applied_payments?: { payment_id: number; payment_no: string; payment_date: string; amount_cents: number }[]
  contact_id: number
  terms_id?: number
  journal_entry_id?: number
  lines: DocumentLineResult[]
}

export interface BillListResponse {
  items: BillSummary[]
  home_currency_code?: string
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface BillPaymentApplicationInput {
  bill_id: number
  amount_cents: number
}

export interface BillPaymentWritePayload {
  id?: number
  payment_type?: 'vendor' | 'employee_reimbursement'
  payment_no?: string
  contact_id: number
  payment_date: string
  paid_from_account_id: number
  payment_method_id?: number
  reference?: string
  amount_cents: number
  currency_code?: string
  memo?: string
  applications: BillPaymentApplicationInput[]
  /** Save and post as one unit, like Laravel BillPaymentPoster. */
  post?: boolean
}

export interface BillPaymentResult {
  id: number
  record_id?: string
  contact_id: number
  contact_name?: string
  payment_type: string
  payment_no: string
  payment_date: string
  paid_from_account_id: number
  paid_from_account_name?: string
  payment_method_id?: number
  payment_method_name?: string
  is_cheque?: boolean
  reference: string
  amount_cents: number
  funding_amount_cents?: number
  funding_currency_code?: string
  funding_fx_rate?: string
  currency_code?: string
  fx_rate?: string
  has_home_amount_cents?: boolean
  home_amount_cents?: number
  memo: string
  status: DocumentStatus
  journal_entry_id?: number
  applications: Array<BillPaymentApplicationInput & { bill_no?: string; due_date?: string }>
  updated: string
}

export interface BillPaymentListResponse {
  items: BillPaymentResult[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface BillPaymentOptions {
  credit_summary?: { credit_cents: number; open_bills_cents: number; net_cents: number } | null
  contacts: { id: number; record_id: string; display_name: string; account_no: string }[]
  accounts: { id: number; code: string; name: string; label: string }[]
  payment_methods: { id: number; name: string; is_cheque: boolean; is_active: boolean; updated: string }[]
  open_bills: {
    bill_id: number
    contact_id: number
    vendor_name: string
    bill_no: string
    bill_date: string
    due_date: string
    balance_cents: number
    currency_code: string
  }[]
  home_currency_code: string
  next_payment_no: string
}

export interface BillPaymentBatchRow {
  bill_id: number
  amount_cents: number
}

export interface BillPaymentBatchPayload {
  payment_date: string
  paid_from_account_id: number
  payment_method_id?: number
  memo?: string
  rows: BillPaymentBatchRow[]
}

export interface AgingRow {
  contact_id: number
  name: string
  current_cents: number
  b1_30_cents: number
  b31_60_cents: number
  b61_90_cents: number
  b90_plus_cents: number
  total_cents: number
}

export interface AgingTotals {
  current: number
  b1_30: number
  b31_60: number
  b61_90: number
  b90_plus: number
  total: number
}

export interface AgingReport {
  as_of: string
  kind: AgingKind
  rows: AgingRow[]
  totals: AgingTotals
}

export type PurchaseOrderStatus = 'open' | 'partial' | 'closed' | 'cancelled' | (string & {})

export interface PurchaseOrderLineInput {
  account_id: number
  description: string
  quantity: string
  unit_price_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
}

export interface PurchaseOrderWritePayload {
  contact_id: number
  new_contact_name?: string
  po_no?: string
  po_date: string
  expected_date?: string
  terms_id?: number
  memo?: string
  vendor_message?: string
  ship_to?: string
  lines: PurchaseOrderLineInput[]
}

export interface PurchaseOrderLineResult {
  id: number
  account_id: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  description: string
  quantity: string
  unit_price_cents: number
  line_subtotal_cents: number
  line_tax_cents: number
  secondary_tax_cents: number
  line_total_cents: number
  line_order: number
  qty_billed: string
  qty_backordered: string
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
}

export interface PurchaseOrderResult {
  bills?: { id: number; bill_no: string; bill_date: string; total_cents: number; status: string }[]
  id: number
  record_id?: string
  contact_id: number
  po_no: string
  po_date: string
  expected_date?: string
  terms_id?: number
  status: PurchaseOrderStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  memo: string
  vendor_message: string
  ship_to: string
  lines: PurchaseOrderLineResult[]
  updated: string
}

export interface PurchaseOrderListResponse {
  items: PurchaseOrderResult[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface PurchaseOrderReceiveLine {
  line_id: number
  quantity: string
}

export type VendorCreditStatus = 'draft' | 'posted' | 'void' | (string & {})

export interface VendorCreditLineInput {
  account_id: number
  description: string
  quantity: string
  unit_price_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
  service_date?: string
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
}

export interface VendorCreditWritePayload {
  contact_id: number
  new_contact_name?: string
  vendor_credit_no?: string
  vendor_credit_date: string
  currency_code?: string
  fx_rate?: string
  memo?: string
  vendor_message?: string
  lines: VendorCreditLineInput[]
}

export interface VendorCreditLineResult {
  id: number
  account_id: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  description: string
  service_date?: string
  quantity: string
  unit_price_cents: number
  line_subtotal_cents: number
  line_tax_cents: number
  secondary_tax_cents: number
  line_total_cents: number
  line_order: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
}

export interface VendorCreditResult {
  id: number
  record_id?: string
  contact_id: number
  vendor_credit_no: string
  vendor_credit_date: string
  status: VendorCreditStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  currency_code?: string
  fx_rate?: string
  home_total_cents?: number
  memo: string
  vendor_message: string
  journal_entry_id?: number
  posted_at?: string
  voided_at?: string
  lines: VendorCreditLineResult[]
  updated: string
}

export interface VendorCreditListResponse {
  items: VendorCreditResult[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface DocumentsApi {
  listInvoices(slug: string, filters?: { q?: string; status?: string; page?: number; per_page?: number }): Promise<InvoiceListResponse>
  getInvoice(slug: string, id: number): Promise<InvoiceResult>
  createInvoice(slug: string, payload: InvoiceWritePayload): Promise<InvoiceResult>
  updateInvoice(slug: string, id: number, payload: InvoiceWritePayload, lease?: DocumentLease): Promise<InvoiceResult>
  deleteInvoice(slug: string, id: number, lease?: DocumentLease): Promise<void>
  refundInvoice(slug: string, id: number, payload: CustomerReceiptRefundPayload, lease?: DocumentLease): Promise<CustomerRefundResult>
  reconcileSettled(slug: string, collection: 'invoices' | 'bills', id?: number): Promise<{ cents: number; documents: number }>
  runInvoiceAction(slug: string, id: number, action: DocumentAction, lease?: DocumentLease): Promise<InvoiceResult>
  saveInvoicePaymentSchedule(
    slug: string,
    id: number,
    requests: InvoicePaymentRequestWrite[],
    lease?: DocumentLease,
  ): Promise<InvoicePaymentSchedule>
  listCreditMemos(slug: string, filters?: { q?: string; status?: string; page?: number; per_page?: number }): Promise<CreditMemoListResponse>
  getCreditMemo(slug: string, id: number): Promise<CreditMemoResult>
  createCreditMemo(slug: string, payload: CreditMemoWritePayload): Promise<CreditMemoResult>
  updateCreditMemo(slug: string, id: number, payload: CreditMemoWritePayload, lease?: DocumentLease): Promise<CreditMemoResult>
  deleteCreditMemo(slug: string, id: number, lease?: DocumentLease): Promise<void>
  refundCreditMemo(slug: string, id: number, payload: CustomerReceiptRefundPayload, lease?: DocumentLease): Promise<CustomerRefundResult>
  runCreditMemoAction(slug: string, id: number, action: DocumentAction, lease?: DocumentLease): Promise<CreditMemoResult>
  listCustomerReceipts(slug: string, filters?: { q?: string; page?: number; per_page?: number }): Promise<{ items: CustomerReceiptResult[]; meta?: { page: number; per_page: number; total: number; total_pages: number } }>
  getCustomerReceipt(slug: string, id: number): Promise<CustomerReceiptResult>
  createCustomerReceipt(
    slug: string,
    payload: CustomerReceiptWritePayload,
  ): Promise<CustomerReceiptResult>
  updateCustomerReceipt(
    slug: string,
    id: number,
    payload: CustomerReceiptWritePayload,
    lease?: DocumentLease,
  ): Promise<CustomerReceiptResult>
  deleteCustomerReceipt(slug: string, id: number, lease?: DocumentLease): Promise<void>
  refundCustomerReceipt(
    slug: string,
    id: number,
    payload: CustomerReceiptRefundPayload,
    lease?: DocumentLease,
  ): Promise<CustomerRefundResult>
  runCustomerReceiptAction(
    slug: string,
    id: number,
    action: DocumentAction,
    lease?: DocumentLease,
  ): Promise<CustomerReceiptResult>
  listBills(slug: string, filters?: { q?: string; status?: string; page?: number; per_page?: number }): Promise<BillListResponse>
  getBill(slug: string, id: number): Promise<BillResult>
  getBillOptions(slug: string): Promise<BillOptions>
  billReferenceExists(slug: string, contactId: number, reference: string, except?: number): Promise<boolean>
  createBill(slug: string, payload: BillWritePayload): Promise<BillResult>
  updateBill(slug: string, id: number, payload: BillWritePayload, lease?: DocumentLease): Promise<BillResult>
  runBillAction(slug: string, id: number, action: DocumentAction, lease?: DocumentLease): Promise<BillResult>
  listBillPayments(slug: string, filters?: { q?: string; status?: string; contact_id?: number; page?: number; per_page?: number }): Promise<BillPaymentListResponse>
  getBillPayment(slug: string, id: number): Promise<BillPaymentResult>
  getBillPaymentOptions(
    slug: string,
    filters?: { role?: 'vendor' | 'employee'; contactId?: number },
  ): Promise<BillPaymentOptions>
  createBillPayment(slug: string, payload: BillPaymentWritePayload): Promise<BillPaymentResult>
  updateBillPayment(
    slug: string,
    id: number,
    payload: BillPaymentWritePayload,
    lease?: DocumentLease,
  ): Promise<BillPaymentResult>
  runBillPaymentAction(
    slug: string,
    id: number,
    action: DocumentAction,
    lease?: DocumentLease,
  ): Promise<BillPaymentResult>
  createBillPaymentBatch(
    slug: string,
    payload: BillPaymentBatchPayload,
  ): Promise<{ payments: BillPaymentResult[]; count: number }>
  listReimbursements(
    slug: string,
    filters?: { q?: string; status?: string; page?: number; per_page?: number },
  ): Promise<{ items: ReimbursementSummary[]; meta?: { page: number; per_page: number; total: number; total_pages: number } }>
  getReimbursement(slug: string, id: number): Promise<ReimbursementResult>
  createReimbursement(slug: string, payload: ReimbursementWritePayload): Promise<ReimbursementResult>
  updateReimbursement(
    slug: string,
    id: number,
    payload: ReimbursementWritePayload,
    lease?: DocumentLease,
  ): Promise<ReimbursementResult>
  deleteReimbursement(slug: string, id: number, lease?: DocumentLease): Promise<void>
  payReimbursement(
    slug: string,
    id: number,
    payload: ReimbursementPaymentPayload,
    lease?: DocumentLease,
  ): Promise<BillPaymentResult>
  runReimbursementAction(
    slug: string,
    id: number,
    action: DocumentAction,
    lease?: DocumentLease,
  ): Promise<ReimbursementResult>
  getReimbursementOptions(slug: string): Promise<ReimbursementOptions>
  getSalesDocumentOptions(
    slug: string,
    screen: 'invoices' | 'credit-memos' | 'customer-receipts',
  ): Promise<SalesDocumentOptions>
  getAgingReport(slug: string, asOf: string, kind: AgingKind): Promise<AgingReport>
  listPurchaseOrders(slug: string, status?: string, filter?: { q?: string; page?: number; per_page?: number }): Promise<PurchaseOrderListResponse>
  getPurchaseOrder(slug: string, id: number): Promise<PurchaseOrderResult>
  createPurchaseOrder(slug: string, payload: PurchaseOrderWritePayload): Promise<PurchaseOrderResult>
  updatePurchaseOrder(
    slug: string,
    id: number,
    payload: PurchaseOrderWritePayload,
  ): Promise<PurchaseOrderResult>
  receivePurchaseOrder(
    slug: string,
    id: number,
    lines: PurchaseOrderReceiveLine[],
  ): Promise<BillResult>
  runPurchaseOrderAction(
    slug: string,
    id: number,
    action: 'cancel',
  ): Promise<PurchaseOrderResult>
  deletePurchaseOrder(slug: string, id: number): Promise<void>
  listVendorCredits(slug: string, filter?: { q?: string; status?: string; page?: number; per_page?: number }): Promise<VendorCreditListResponse>
  getVendorCredit(slug: string, id: number): Promise<VendorCreditResult>
  createVendorCredit(slug: string, payload: VendorCreditWritePayload): Promise<VendorCreditResult>
  updateVendorCredit(
    slug: string,
    id: number,
    payload: VendorCreditWritePayload,
  ): Promise<VendorCreditResult>
  runVendorCreditAction(
    slug: string,
    id: number,
    action: DocumentAction,
  ): Promise<VendorCreditResult>
  deleteVendorCredit(slug: string, id: number): Promise<void>
}

export interface DocumentsApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class DocumentsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'DocumentsApiError'
    this.status = status
    this.payload = payload
  }
}

const QUANTITY_INPUT = /^[+-]?(?:\d+(?:\.\d{0,4})?|\.\d{1,4})$/

/**
 * Parses a quantity string into units scaled by 10,000 (the server keeps up to
 * four decimal places). Returns null for anything else.
 */
export function parseQuantityToScaledUnits(raw: string): number | null {
  const trimmed = raw.trim()
  if (!QUANTITY_INPUT.test(trimmed)) {
    return null
  }
  const negative = trimmed.startsWith('-')
  const body = trimmed.replace(/^[+-]/, '')
  const [wholePart, fractionPart = ''] = body.split('.')
  const whole = wholePart === '' ? '0' : wholePart
  if (whole.replace(/^0+/, '').length > 9) {
    return null
  }
  const fraction = `${fractionPart}0000`.slice(0, 4)
  let value = BigInt(whole) * 10000n + BigInt(fraction)
  if (negative) {
    value = -value
  }
  if (value > BigInt(Number.MAX_SAFE_INTEGER) || value < BigInt(Number.MIN_SAFE_INTEGER)) {
    return null
  }
  return Number(value)
}

/**
 * Exact line subtotal in cents for `unitPriceCents × quantity`, truncated
 * toward zero like Laravel's TaxCalculator::line (intdiv) and the server's
 * document line multiplication.
 */
export function lineSubtotalCents(unitPriceCents: number, quantity: string): number | null {
  if (!Number.isSafeInteger(unitPriceCents)) {
    return null
  }
  const scaled = parseQuantityToScaledUnits(quantity)
  if (scaled === null) {
    return null
  }
  const numerator = BigInt(unitPriceCents) * BigInt(scaled)
  const denominator = 10000n
  const negative = numerator < 0n
  const absolute = negative ? -numerator : numerator
  const quotient = absolute / denominator
  const result = negative ? -quotient : quotient
  if (result > BigInt(Number.MAX_SAFE_INTEGER) || result < BigInt(Number.MIN_SAFE_INTEGER)) {
    return null
  }
  return Number(result)
}

export function createDocumentsApi(options: DocumentsApiOptions = {}): DocumentsApi & SalesReceiptsApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }

    let body = init.body
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }

    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new DocumentsApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new DocumentsApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown, lease?: SalesReceiptLease): Promise<T> {
    return request<T>(path, {
      method,
      ...(lease ? { headers: { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } } : {}),
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function documentPath(slug: string, segment: string, id?: number): string {
    const base = `${companyBase(slug)}/${segment}`
    return id === undefined ? base : `${base}/${encodeURIComponent(String(id))}`
  }

  function actionPath(slug: string, segment: string, id: number, action: string): string {
    return `${documentPath(slug, segment, id)}/actions/${action}`
  }

  return {
    listInvoices(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.status) query.set('status', filters.status)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'invoices')
      if (filters.page) {
        return request<InvoiceListResponse>(query.size ? `${path}?${query}` : path)
      }
      return listAll<InvoiceListResponse>(request, query.size ? `${path}?${query}` : path)
    },

    getInvoice(slug, id) {
      return request<InvoiceResult>(documentPath(slug, 'invoices', id))
    },

    createInvoice(slug, payload) {
      return json<InvoiceResult>(documentPath(slug, 'invoices'), 'POST', payload)
    },

    updateInvoice(slug, id, payload, lease) {
      return json<InvoiceResult>(documentPath(slug, 'invoices', id), 'PUT', payload, lease)
    },

    async deleteInvoice(slug, id, lease) {
      await json<null>(documentPath(slug, 'invoices', id), 'DELETE', undefined, lease)
    },

    refundInvoice(slug, id, payload, lease) {
      return json<CustomerRefundResult>(actionPath(slug, 'invoices', id, 'refund'), 'POST', payload, lease)
    },

    reconcileSettled(slug, collection, id) {
      const path = id === undefined
        ? `${companyBase(slug)}/reports/open-${collection}/reconcile`
        : `${documentPath(slug, collection, id)}/actions/reconcile`
      return json<{ cents: number; documents: number }>(path, 'POST')
    },

    runInvoiceAction(slug, id, action, lease) {
      return json<InvoiceResult>(actionPath(slug, 'invoices', id, action), 'POST', undefined, lease)
    },

    saveInvoicePaymentSchedule(slug, id, requests, lease) {
      return json<InvoicePaymentSchedule>(
        `${documentPath(slug, 'invoices', id)}/payment-schedule`,
        'PUT',
        requests,
        lease,
      )
    },

    listCreditMemos(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.status) query.set('status', filters.status)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'credit-memos')
      if (filters.page) {
        return request<CreditMemoListResponse>(query.size ? `${path}?${query}` : path)
      }
      return listAll<CreditMemoListResponse>(request, query.size ? `${path}?${query}` : path)
    },

    getCreditMemo(slug, id) {
      return request<CreditMemoResult>(documentPath(slug, 'credit-memos', id))
    },

    createCreditMemo(slug, payload) {
      return json<CreditMemoResult>(documentPath(slug, 'credit-memos'), 'POST', payload)
    },

    updateCreditMemo(slug, id, payload, lease) {
      return json<CreditMemoResult>(documentPath(slug, 'credit-memos', id), 'PUT', payload, lease)
    },

    async deleteCreditMemo(slug, id, lease) {
      await json<null>(documentPath(slug, 'credit-memos', id), 'DELETE', undefined, lease)
    },

    refundCreditMemo(slug, id, payload, lease) {
      return json<CustomerRefundResult>(actionPath(slug, 'credit-memos', id, 'refund'), 'POST', payload, lease)
    },

    runCreditMemoAction(slug, id, action, lease) {
      return json<CreditMemoResult>(actionPath(slug, 'credit-memos', id, action), 'POST', undefined, lease)
    },

    getSalesReceiptOptions(slug) {
      return request(documentPath(slug, 'sales-receipts/options'))
    },

    listSalesReceipts(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'sales-receipts')
      return request(query.size ? `${path}?${query}` : path)
    },

    getSalesReceipt(slug, id) {
      return request(documentPath(slug, 'sales-receipts', id))
    },

    createSalesReceipt(slug, payload) {
      return json(documentPath(slug, 'sales-receipts'), 'POST', payload)
    },

    updateSalesReceipt(slug, id, payload, lease) {
      return json(documentPath(slug, 'sales-receipts', id), 'PUT', payload, lease)
    },

    runSalesReceiptAction(slug, id, action, lease) {
      return json(actionPath(slug, 'sales-receipts', id, action), 'POST', undefined, lease)
    },

    deleteSalesReceipt(slug, id, lease) {
      return json(documentPath(slug, 'sales-receipts', id), 'DELETE', undefined, lease)
    },

    listCustomerReceipts(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'customer-receipts')
      return request<{ items: CustomerReceiptResult[] }>(query.size ? `${path}?${query}` : path)
    },

    getCustomerReceipt(slug, id) {
      return request<CustomerReceiptResult>(documentPath(slug, 'customer-receipts', id))
    },

    createCustomerReceipt(slug, payload) {
      return json<CustomerReceiptResult>(
        documentPath(slug, 'customer-receipts'),
        'POST',
        payload,
      )
    },

    updateCustomerReceipt(slug, id, payload, lease) {
      return json<CustomerReceiptResult>(
        documentPath(slug, 'customer-receipts', id),
        'PUT',
        payload,
        lease,
      )
    },

    async deleteCustomerReceipt(slug, id, lease) {
      await json<null>(documentPath(slug, 'customer-receipts', id), 'DELETE', undefined, lease)
    },

    refundCustomerReceipt(slug, id, payload, lease) {
      return json<CustomerRefundResult>(
        actionPath(slug, 'customer-receipts', id, 'refund'),
        'POST',
        payload,
        lease,
      )
    },

    runCustomerReceiptAction(slug, id, action, lease) {
      return json<CustomerReceiptResult>(
        actionPath(slug, 'customer-receipts', id, action),
        'POST',
        undefined,
        lease,
      )
    },

    listBills(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.status) query.set('status', filters.status)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'bills')
      if (filters.page) {
        return request<BillListResponse>(query.size ? `${path}?${query}` : path)
      }
      return listAll<BillListResponse>(request, query.size ? `${path}?${query}` : path)
    },

    getBill(slug, id) {
      return request<BillResult>(documentPath(slug, 'bills', id))
    },

    async billReferenceExists(slug, contactId, reference, except) {
      const query = new URLSearchParams({ contact_id: String(contactId), vendor_reference: reference, except: String(except ?? 0) })
      return (await request<{ duplicate: boolean }>(`${documentPath(slug, 'bills/duplicate')}?${query}`)).duplicate
    },

    getBillOptions(slug) {
      return request<BillOptions>(documentPath(slug, 'bills/options'))
    },

    createBill(slug, payload) {
      return json<BillResult>(documentPath(slug, 'bills'), 'POST', payload)
    },

    updateBill(slug, id, payload, lease) {
      return json<BillResult>(documentPath(slug, 'bills', id), 'PUT', payload, lease)
    },

    runBillAction(slug, id, action, lease) {
      return json<BillResult>(actionPath(slug, 'bills', id, action), 'POST', undefined, lease)
    },

    listReimbursements(slug, filters = {}) {
      const query = new URLSearchParams()
      if (filters.q) query.set('q', filters.q)
      if (filters.status) query.set('status', filters.status)
      if (filters.page) query.set('page', String(filters.page))
      if (filters.per_page) query.set('per_page', String(filters.per_page))
      const path = documentPath(slug, 'reimbursements')
      return request<{ items: ReimbursementSummary[]; meta?: { page: number; per_page: number; total: number; total_pages: number } }>(query.size ? `${path}?${query}` : path)
    },

    getReimbursement(slug, id) {
      return request<ReimbursementResult>(documentPath(slug, 'reimbursements', id))
    },

    createReimbursement(slug, payload) {
      return json<ReimbursementResult>(documentPath(slug, 'reimbursements'), 'POST', payload)
    },

    updateReimbursement(slug, id, payload, lease) {
      return json<ReimbursementResult>(documentPath(slug, 'reimbursements', id), 'PUT', payload, lease)
    },

    async deleteReimbursement(slug, id, lease) {
      await json<null>(documentPath(slug, 'reimbursements', id), 'DELETE', undefined, lease)
    },

    payReimbursement(slug, id, payload, lease) {
      return json<BillPaymentResult>(
        `${documentPath(slug, 'reimbursements', id)}/payments`,
        'POST',
        payload,
        lease,
      )
    },

    runReimbursementAction(slug, id, action, lease) {
      return json<ReimbursementResult>(actionPath(slug, 'reimbursements', id, action), 'POST', undefined, lease)
    },

    getReimbursementOptions(slug) {
      return request<ReimbursementOptions>(documentPath(slug, 'reimbursements/options'))
    },

    getSalesDocumentOptions(slug, screen) {
      return request<SalesDocumentOptions>(documentPath(slug, `${screen}/options`))
    },

    listBillPayments(slug, filters) {
      const query = new URLSearchParams()
      if (filters?.q) query.set('q', filters.q)
      if (filters?.status) query.set('status', filters.status)
      if (filters?.contact_id) query.set('contact_id', String(filters.contact_id))
      if (filters?.page) query.set('page', String(filters.page))
      if (filters?.per_page) query.set('per_page', String(filters.per_page))
      const suffix = query.toString()
      if (filters?.page) {
        return request<BillPaymentListResponse>(`${documentPath(slug, 'bill-payments')}${suffix ? `?${suffix}` : ''}`)
      }
      return listAll<BillPaymentListResponse>(
        request,
        `${documentPath(slug, 'bill-payments')}${suffix ? `?${suffix}` : ''}`,
      )
    },

    getBillPayment(slug, id) {
      return request<BillPaymentResult>(documentPath(slug, 'bill-payments', id))
    },

    getBillPaymentOptions(slug, filters) {
      const query = new URLSearchParams()
      if (filters?.role) query.set('role', filters.role)
      if (filters?.contactId) query.set('contact_id', String(filters.contactId))
      const suffix = query.toString()
      return request<BillPaymentOptions>(
        `${documentPath(slug, 'bill-payments')}/options${suffix ? `?${suffix}` : ''}`,
      )
    },

    createBillPayment(slug, payload) {
      return json<BillPaymentResult>(documentPath(slug, 'bill-payments'), 'POST', payload)
    },

    updateBillPayment(slug, id, payload, lease) {
      return json<BillPaymentResult>(documentPath(slug, 'bill-payments', id), 'PUT', payload, lease)
    },

    runBillPaymentAction(slug, id, action, lease) {
      return json<BillPaymentResult>(actionPath(slug, 'bill-payments', id, action), 'POST', undefined, lease)
    },

    createBillPaymentBatch(slug, payload) {
      return json<{ payments: BillPaymentResult[]; count: number }>(
        `${documentPath(slug, 'bill-payments')}/batch`,
        'POST',
        payload,
      )
    },

    getAgingReport(slug, asOf, kind) {
      const query = new URLSearchParams({ kind, as_of: asOf })
      return request<AgingReport>(`${companyBase(slug)}/reports/aging?${query.toString()}`)
    },

    listPurchaseOrders(slug, status, filter = {}) {
      const query = new URLSearchParams()
      if (status) query.set('status', status)
      if (filter.q) query.set('q', filter.q)
      if (filter.page) query.set('page', String(filter.page))
      if (filter.per_page) query.set('per_page', String(filter.per_page))
      const path = documentPath(slug, 'purchase-orders')
      return request<PurchaseOrderListResponse>(query.size ? `${path}?${query}` : path)
    },

    getPurchaseOrder(slug, id) {
      return request<PurchaseOrderResult>(documentPath(slug, 'purchase-orders', id))
    },

    createPurchaseOrder(slug, payload) {
      return json<PurchaseOrderResult>(documentPath(slug, 'purchase-orders'), 'POST', payload)
    },

    updatePurchaseOrder(slug, id, payload) {
      return json<PurchaseOrderResult>(
        documentPath(slug, 'purchase-orders', id),
        'PUT',
        payload,
      )
    },

    receivePurchaseOrder(slug, id, lines) {
      return json<BillResult>(`${documentPath(slug, 'purchase-orders', id)}/actions/receive`, 'POST', {
        lines,
      })
    },

    runPurchaseOrderAction(slug, id, action) {
      return json<PurchaseOrderResult>(
        `${documentPath(slug, 'purchase-orders', id)}/actions/${action}`,
        'POST',
      )
    },

    async deletePurchaseOrder(slug, id) {
      await request<null>(documentPath(slug, 'purchase-orders', id), { method: 'DELETE' })
    },

    listVendorCredits(slug, filter = {}) {
      const query = new URLSearchParams()
      if (filter.q) query.set('q', filter.q)
      if (filter.status) query.set('status', filter.status)
      if (filter.page) query.set('page', String(filter.page))
      if (filter.per_page) query.set('per_page', String(filter.per_page))
      const path = documentPath(slug, 'vendor-credits')
      return request<VendorCreditListResponse>(query.size ? `${path}?${query}` : path)
    },

    getVendorCredit(slug, id) {
      return request<VendorCreditResult>(documentPath(slug, 'vendor-credits', id))
    },

    createVendorCredit(slug, payload) {
      return json<VendorCreditResult>(documentPath(slug, 'vendor-credits'), 'POST', payload)
    },

    updateVendorCredit(slug, id, payload) {
      return json<VendorCreditResult>(
        documentPath(slug, 'vendor-credits', id),
        'PUT',
        payload,
      )
    },

    runVendorCreditAction(slug, id, action) {
      return json<VendorCreditResult>(
        `${documentPath(slug, 'vendor-credits', id)}/actions/${action}`,
        'POST',
      )
    },

    async deleteVendorCredit(slug, id) {
      await request<null>(documentPath(slug, 'vendor-credits', id), { method: 'DELETE' })
    },
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Documents request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const documentsApi = createDocumentsApi()
