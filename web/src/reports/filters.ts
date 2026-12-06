interface Filter {
  label: string
  type?: 'date' | 'number' | 'text'
  options?: Record<string, string>
  min?: number
  step?: string
}

const periods = {
  custom: 'Custom dates',
  this_month: 'This month',
  this_month_to_date: 'This month to date',
  last_month: 'Last month',
  this_fiscal_quarter: 'This fiscal quarter',
  this_fiscal_quarter_to_date: 'This fiscal quarter to date',
  last_fiscal_quarter: 'Last fiscal quarter',
  this_fiscal_year: 'This fiscal year',
  this_fiscal_year_to_date: 'This fiscal year to date',
  last_fiscal_year: 'Last fiscal year',
  last_fiscal_year_to_date: 'Last fiscal year to date',
  all: 'All dates',
}

const filters: Record<string, Filter> = {
  start: { label: 'From', type: 'date' },
  end: { label: 'Through', type: 'date' },
  from: { label: 'From', type: 'date' },
  to: { label: 'Through', type: 'date' },
  through: { label: 'Through', type: 'date' },
  as_of: { label: 'As of', type: 'date' },
  range: { label: 'Date range', options: periods },
  period: { label: 'Period', options: periods },
  compare: { label: 'Compare with', options: { off: 'Off', prior_period: 'Prior period', prior_year: 'Prior year' } },
  neg: { label: 'Negative numbers', options: { minus: '-1,234.56', paren: '(1,234.56)', red: '-1,234.56 in red' } },
  units: { label: 'Show numbers', options: { cents: '1,234.56', whole: '1,235', thousands: 'Thousands' } },
  basis: { label: 'Accounting basis', options: { accrual: 'Accrual', cash: 'Cash' } },
  class: { label: 'Class', options: {} },
  location: { label: 'Location', options: {} },
  fund: { label: 'Fund', options: {} },
  account: { label: 'Account', options: {} },
  contact: { label: 'Contact', options: {} },
  budget: { label: 'Budget', options: {} },
  agency: { label: 'Tax agency', options: {} },
  item: { label: 'Item', options: {} },
  q: { label: 'Search' },
  per: { label: 'Rows per page', type: 'number', min: 1 },
  year: { label: 'Year', type: 'number', min: 1 },
  open_only: { label: 'Unapplied credits', options: { true: 'Exclude unapplied credits', false: 'Include unapplied credits' } },
  inactive: { label: 'Inactive records', options: { true: 'Include inactive records', false: 'Active records only' } },
  active: { label: 'Membership records', options: { true: 'Active members only', false: 'All members' } },
  all: { label: 'Vendor payments', options: { true: 'All tracked vendors', false: 'At or above the filing threshold' } },
  granularity: { label: 'Forecast interval', options: { week: 'Weekly', month: 'Monthly' } },
  floor: { label: 'Minimum cash balance', type: 'number', step: '0.01' },
  doubtfulDays: { label: 'Doubtful after days overdue', type: 'number', min: 0 },
  balance_type: { label: 'Balance type', options: { fiscal: 'Fiscal year', cumulative: 'Cumulative' } },
  group: { label: 'Group by', options: { none: 'None', account: 'Account', contact: 'Contact', month: 'Month', source: 'Source' } },
  source: { label: 'Source' },
  action: { label: 'Accounting action' },
  event: { label: 'Security event' },
  metric: { label: 'Metric', options: { variance: 'Variance', actual: 'Actual', budget: 'Budget' } },
  kind: { label: 'Statement type', options: { ar: 'Receivable', ap: 'Payable' } },
  dir: { label: 'Sort direction', options: { asc: 'Ascending', desc: 'Descending' } },
  bucket: { label: 'Tax detail', options: { collected: 'Collected', paid: 'Paid' } },
}

export function filterLabel(key: string): string {
  return key.replace(/_/g, ' ').replace(/^[a-z]/, (letter) => letter.toUpperCase())
}

export function reportFilter(key: string, parameter: string, view?: string): Filter {
  if (key === 'reports.trial-balance' && parameter === 'type') {
    return { label: 'Account type', options: { all: 'All types', asset: 'Asset', liability: 'Liability', equity: 'Equity', income: 'Income', expense: 'Expense' } }
  }
  if (parameter === 'contact') {
    if (key === 'reports.ar-aging' || key === 'reports.sales-by-customer') return { label: 'Customer', options: {} }
    if (['reports.ap-aging', 'reports.purchases-by-vendor', 'reports.vendor-activity'].includes(key)) return { label: 'Vendor', options: {} }
  }
  if (parameter === 'sort') {
    let options: Record<string, string> = { name: 'Name' }
    if (key === 'reports.account-list') options = { code: 'Code', name: 'Name', type: 'Type', balance: 'Balance' }
    else if (key.endsWith('-contact-list')) options = { name: 'Name', open_balance: 'Open balance' }
    else if (key === 'reports.open-invoices') options = { invoice_no: 'Invoice number', name: 'Name', invoice_date: 'Invoice date', due_date: 'Due date', total: 'Total', paid: 'Paid', balance: 'Balance' }
    else if (key === 'reports.open-bills') options = { bill_no: 'Bill number', name: 'Name', bill_date: 'Bill date', due_date: 'Due date', total: 'Total', paid: 'Paid', balance: 'Balance' }
    else if (key.endsWith('-aging')) options = view === 'detail'
      ? { doc_no: 'Document number', name: 'Name', doc_date: 'Document date', due_date: 'Due date', days_overdue: 'Days overdue', balance: 'Balance' }
      : { name: 'Name', current: 'Current', b1_30: '1–30 days', b31_60: '31–60 days', b61_90: '61–90 days', b90_plus: '90+ days', total: 'Total' }
    return { label: 'Sort by', options }
  }
  if (parameter === 'view') {
    if (key === 'reports.audit-log') return { label: 'Log', options: { accounting: 'Accounting', security: 'Security' } }
    if (key === 'reports.sales-by-rep-detail') return { label: 'View', options: { documents: 'Documents', accounts: 'Accounts' } }
    return { label: 'View', options: { summary: 'Summary', detail: 'Detail' } }
  }
  return filters[parameter] ?? { label: filterLabel(parameter) }
}
