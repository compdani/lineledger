<?php

declare(strict_types=1);

namespace LineLedger\MigrationOracle;

use App\Actions\Companies\CreateCompany;
use App\Actions\Fundraising\EnsureFundraisingAccounts;
use App\Actions\Fundraising\SaveDonation;
use App\Actions\Fundraising\SaveGrant;
use App\Actions\Membership\BillMemberDues;
use App\Actions\Membership\SaveMember;
use App\Actions\MasterData\SaveMembershipLevel;
use App\Enums\AccountType;
use App\Enums\AccountSubtype;
use App\Enums\AuditAction;
use App\Enums\JurisdictionCapability;
use App\Enums\Country;
use App\Enums\DataMigrationMode;
use App\Enums\DataMigrationStatus;
use App\Enums\OrganizationType;
use App\Enums\SecurityEvent;
use App\Models\Account;
use App\Models\Budget;
use App\Models\BillPayment;
use App\Models\Cheque;
use App\Models\Company;
use App\Models\Contact;
use App\Models\DataMigrationRun;
use App\Models\Expense;
use App\Models\Fund;
use App\Models\Member;
use App\Models\Invoice;
use App\Models\Item;
use App\Models\JournalEntry;
use App\Models\StockLayer;
use App\Models\StockMovement;
use App\Models\TaxAgency;
use App\Models\User;
use App\Models\EmployeePayrollProfile;
use App\Models\PayRun;
use App\Models\PaymentMethod;
use App\Models\PaymentTerm;
use App\Models\SecurityLog;
use App\Models\TaxCode;
use App\Services\Audit\AccountingAuditRecorder;
use App\Services\Fundraising\DonationPoster;
use App\Services\Fundraising\FundraisingReportCalculator;
use App\Services\Fundraising\GrantPoster;
use App\Services\Fundraising\RecognizeDeferredContribution;
use App\Services\Migration\ContactLinkBackfiller;
use App\Services\Migration\ImportContext;
use App\Services\Migration\Importers\ChartOfAccountsImporter;
use App\Services\Migration\Importers\CustomersImporter;
use App\Services\Migration\Importers\FixedAssetsImporter;
use App\Services\Migration\Importers\GeneralLedgerReplayImporter;
use App\Services\Migration\Importers\InventoryOpeningBalanceImporter;
use App\Services\Migration\Importers\ItemsImporter;
use App\Services\Migration\Importers\OpenBillsImporter;
use App\Services\Migration\Importers\OpenInvoicesImporter;
use App\Services\Migration\Importers\TrialBalanceImporter;
use App\Services\Migration\Importers\VendorsImporter;
use App\Services\Migration\ImportResult;
use App\Services\Migration\QuickBooksMigrationService;
use App\Services\Migration\SystemAccountMapper;
use App\Services\Proof\ProofValidator;
use App\Services\Proof\ScenarioBuilder;
use App\Services\Reporting\CashBasisCalculator;
use App\Services\Reporting\CashflowForecaster;
use App\Services\Reporting\ContactStatementBuilder;
use App\Services\Reporting\InventoryReportBuilder;
use App\Services\Reporting\OpenDocumentAgingBuilder;
use App\Services\Reporting\PayrollRegisterCalculator;
use App\Services\Reporting\ReportCalculator;
use App\Services\Reporting\SalesPurchaseReportBuilder;
use App\Services\Reporting\VendorActivityBuilder;
use App\Support\Tax\Form1099Threshold;
use App\Support\Reporting\StatementLabels;
use Carbon\CarbonImmutable;
use Illuminate\Support\Facades\Auth;
use Illuminate\Support\Facades\DB;

/**
 * Builds deterministic, synthetic LineLedger books through the real Laravel
 * posting/import pipeline and returns normalised evidence suitable for a
 * committed golden snapshot.
 *
 * No fixture here contains live data. Companies, contacts, account names and
 * amounts are invented; dates and iteration order are fixed so SQLite and MySQL
 * produce byte-identical snapshots (after the documented normalisation).
 */
final class ScenarioRunner
{
    private const OPENING_BALANCE = 'quickbooks-opening-balance';

    private const FULL_HISTORY_CSV = 'quickbooks-full-history-journal-csv';

    private const FULL_HISTORY_IIF = 'quickbooks-full-history-iif';

    private const FULL_HISTORY_RECONSTRUCTION = 'quickbooks-full-history-reconstruction';

    private const FULL_HISTORY_IIF_RECONSTRUCTION = 'quickbooks-full-history-iif-reconstruction';

    private const REPRESENTATIVE_LEDGER = 'representative-ledger';

    private const STAFF_REPORTS = 'staff-reports';

    private const US_1099 = 'us-1099';

    private const COMPANY_DEFAULTS_US = 'company-defaults-us';

    private const LARGE_IMPORT = 'quickbooks-large-import';

    /**
     * @var array<string, array{description: string, fixtures: list<string>}>
     */
    private const SCENARIOS = [
        self::OPENING_BALANCE => [
            'description' => 'QuickBooks Opening Balance: native Account/Customer/Vendor/Open Invoice exports, template items/bills/inventory/assets/trial balance, control remapping and final lock.',
            'fixtures' => [
                'quickbooks/opening-balance/accounts.csv',
                'quickbooks/opening-balance/customers.csv',
                'quickbooks/opening-balance/vendors.csv',
                'quickbooks/opening-balance/items.csv',
                'quickbooks/opening-balance/open-invoices.csv',
                'quickbooks/opening-balance/open-bills.csv',
                'quickbooks/opening-balance/inventory-opening.csv',
                'quickbooks/opening-balance/fixed-assets.csv',
                'quickbooks/opening-balance/trial-balance.csv',
            ],
        ],
        self::FULL_HISTORY_CSV => [
            'description' => 'QuickBooks Full History via a native Journal CSV export: multi-file replay, overlap dedupe, rounding tolerance, skipped zero-dollar rows, diagnostics and locked-company rejection.',
            'fixtures' => [
                'quickbooks/full-history-journal-csv/account-listing.csv',
                'quickbooks/full-history-journal-csv/journal-2024.csv',
                'quickbooks/full-history-journal-csv/journal-2025.csv',
                'quickbooks/full-history-journal-csv/journal-overlap.csv',
                'quickbooks/full-history-journal-csv/journal-diagnostics.csv',
                'quickbooks/full-history-journal-csv/journal-locked.csv',
            ],
        ],
        self::FULL_HISTORY_IIF => [
            'description' => 'QuickBooks Full History via native IIF: !ACCNT type declarations, TRNS/SPL/ENDTRNS blocks, split lines, overlap dedupe, rounding tolerance, skipped zero-dollar rows, diagnostics and locked-company rejection.',
            'fixtures' => [
                'quickbooks/full-history-iif/accounts.iif',
                'quickbooks/full-history-iif/transactions-2024.iif',
                'quickbooks/full-history-iif/transactions-2025.iif',
                'quickbooks/full-history-iif/transactions-overlap.iif',
                'quickbooks/full-history-iif/transactions-diagnostics.iif',
                'quickbooks/full-history-iif/transactions-locked.iif',
            ],
        ],
        self::FULL_HISTORY_RECONSTRUCTION => [
            'description' => 'QuickBooks Full History with document reconstruction: supported invoice, credit memo, receipt, bill, bill payment, deposit and cheque documents, oldest-first applications, control-line contact backfill, unsupported/no-contact fallbacks, separate open-invoice and open-bill steps kept out of replay, rollback and relock choices.',
            'fixtures' => [
                'quickbooks/full-history-reconstruction/accounts.csv',
                'quickbooks/full-history-reconstruction/customers.csv',
                'quickbooks/full-history-reconstruction/vendors.csv',
                'quickbooks/full-history-reconstruction/journal-2024.csv',
                'quickbooks/full-history-reconstruction/journal-2025.csv',
                'quickbooks/full-history-reconstruction/open-invoices.csv',
                'quickbooks/full-history-reconstruction/open-bills.csv',
            ],
        ],
        self::FULL_HISTORY_IIF_RECONSTRUCTION => [
            'description' => 'QuickBooks IIF Full History with document reconstruction: supported invoice, credit memo, receipt, bill, bill payment, deposit and cheque documents, oldest-first applications, control-line contact backfill, unsupported/no-contact fallbacks, separate open-invoice and open-bill steps kept out of replay, rollback and relock choices.',
            'fixtures' => [
                'quickbooks/full-history-reconstruction/accounts.csv',
                'quickbooks/full-history-reconstruction/customers.csv',
                'quickbooks/full-history-reconstruction/vendors.csv',
                'quickbooks/full-history-reconstruction/journal-2024.iif',
                'quickbooks/full-history-reconstruction/journal-2025.iif',
                'quickbooks/full-history-reconstruction/open-invoices.csv',
                'quickbooks/full-history-reconstruction/open-bills.csv',
            ],
        ],
        self::STAFF_REPORTS => [
            'description' => 'Staff report rows and totals generated from the representative synthetic ledger.',
            'fixtures' => [],
        ],
        self::US_1099 => [
            'description' => 'US 1099 threshold boundaries, disbursement sources, card exclusions and year-end date cutoffs.',
            'fixtures' => [],
        ],
        self::COMPANY_DEFAULTS_US => [
            'description' => 'The chart of accounts, payment terms, payment methods, sales-tax agency and codes, inventory defaults and in-scope jurisdiction capabilities seeded by CreateCompany for a US company.',
            'fixtures' => [],
        ],
        self::REPRESENTATIVE_LEDGER => [
            'description' => 'Representative three-year ledger built through the existing Save/Post pipeline and validated by the existing ProofValidator, with cash-basis and aging evidence.',
            'fixtures' => [],
        ],
        self::LARGE_IMPORT => [
            'description' => 'A deterministic 2,001-transaction QuickBooks Journal CSV generated at runtime, replayed through the production importer with auto-created accounts and measured by the runner.',
            'fixtures' => [],
        ],
    ];

    /**
     * @return list<string>
     */
    public static function keys(): array
    {
        return array_keys(self::SCENARIOS);
    }

    /**
     * @return list<string>
     */
    public static function fixtures(string $key): array
    {
        return self::SCENARIOS[$key]['fixtures'] ?? throw new \InvalidArgumentException("Unknown oracle scenario [{$key}].");
    }

    /**
     * @return array<string, mixed>
     */
    public static function run(string $key): array
    {
        if (! isset(self::SCENARIOS[$key])) {
            throw new \InvalidArgumentException("Unknown oracle scenario [{$key}].");
        }

        app()->forgetInstance('current_company');

        try {
            $evidence = match ($key) {
                self::OPENING_BALANCE => self::quickBooksOpeningBalance(),
                self::FULL_HISTORY_CSV => self::quickBooksFullHistory(self::FULL_HISTORY_CSV, 'csv'),
                self::FULL_HISTORY_IIF => self::quickBooksFullHistory(self::FULL_HISTORY_IIF, 'iif'),
                self::FULL_HISTORY_RECONSTRUCTION => self::quickBooksFullHistoryReconstruction($key, 'csv'),
                self::FULL_HISTORY_IIF_RECONSTRUCTION => self::quickBooksFullHistoryReconstruction($key, 'iif'),
                self::REPRESENTATIVE_LEDGER => self::representativeLedger(),
                self::STAFF_REPORTS => self::staffReports(),
                self::US_1099 => self::us1099(),
                self::COMPANY_DEFAULTS_US => self::usCompanyDefaults(),
                self::LARGE_IMPORT => self::largeQuickBooksImport(),
            };
        } finally {
            app()->forgetInstance('current_company');
            Auth::logout();
        }

        return [
            'oracle' => $key,
            'format_version' => Snapshot::FORMAT_VERSION,
            'description' => self::SCENARIOS[$key]['description'],
            'fixtures' => Snapshot::fixtureManifest(self::fixtureRoot(), self::fixtures($key)),
            'evidence' => $evidence,
        ];
    }

    public static function fixtureRoot(): string
    {
        return dirname(__DIR__).DIRECTORY_SEPARATOR.'fixtures';
    }

    private static function fixture(string $relativePath): string
    {
        $path = self::fixtureRoot().DIRECTORY_SEPARATOR.$relativePath;

        if (! is_file($path)) {
            throw new \RuntimeException("Fixture not found: {$relativePath}");
        }

        return $path;
    }

    private static function companyFor(string $scenarioKey, string $name, ?string $suffix = null): Company
    {
        $user = User::factory()->create([
            'name' => 'Oracle Runner',
            'email' => "oracle+{$scenarioKey}".($suffix !== null ? "-{$suffix}" : '').'@lineledger.test',
        ]);

        Auth::login($user);

        $company = Company::factory()->create([
            'name' => $name,
            'address_country' => 'CA',
            'currency_code' => 'CAD',
            'fiscal_year_start_month' => 1,
            'locale' => 'en',
        ]);

        app()->instance('current_company', $company);

        return $company;
    }

    private static function migrationRun(Company $company, DataMigrationMode $mode, CarbonImmutable $conversionDate, array $overrides = []): DataMigrationRun
    {
        return DataMigrationRun::withoutGlobalScopes()->create(array_merge([
            'company_id' => $company->id,
            'status' => DataMigrationStatus::InProgress,
            'mode' => $mode,
            'conversion_date' => $conversionDate,
            'current_step' => 1,
            'step_results' => [],
            'open_invoices_use_original_date' => true,
            'open_bills_use_original_date' => true,
            'auto_create_accounts' => false,
            'link_contact_names' => true,
            'reconstruct_documents' => false,
            'started_at' => CarbonImmutable::create(2026, 1, 1, 0, 0, 0),
        ], $overrides));
    }

    /**
     * @param  array<string, mixed>  $overrides
     */
    private static function context(Company $company, DataMigrationRun $run, CarbonImmutable $conversionDate, array $overrides = []): ImportContext
    {
        return new ImportContext(
            company: $company,
            run: $run,
            conversionDate: $conversionDate,
            useOriginalDates: $overrides['useOriginalDates'] ?? true,
            sourceFormat: $overrides['sourceFormat'] ?? 'csv',
            autoCreateAccounts: $overrides['autoCreateAccounts'] ?? false,
            linkContactNames: $overrides['linkContactNames'] ?? true,
            reconstructDocuments: $overrides['reconstructDocuments'] ?? false,
            accountTypesPath: $overrides['accountTypesPath'] ?? null,
        );
    }

    /**
     * @return array<string, mixed>
     */
    private static function quickBooksOpeningBalance(): array
    {
        $company = self::companyFor(self::OPENING_BALANCE, 'Oracle Opening Balance Co.');
        $conversionDate = CarbonImmutable::create(2026, 7, 31);
        $run = self::migrationRun($company, DataMigrationMode::OpeningBalance, $conversionDate, [
            'current_step' => 12,
        ]);
        $ctx = self::context($company, $run, $conversionDate);

        $imports = [];
        $addImport = function (string $step, ImportResult $result) use (&$imports): void {
            $imports[] = ['step' => $step, 'result' => self::importResult($result)];
        };

        $addImport('chart_of_accounts', app(ChartOfAccountsImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/accounts.csv'),
            $ctx,
        ));

        $accountIds = Account::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->pluck('id', 'code');

        app(SystemAccountMapper::class)->commit($company, [
            'accounts_receivable' => (int) $accountIds['8802'],
            'accounts_payable' => (int) $accountIds['8803'],
        ]);

        $addImport('customers', app(CustomersImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/customers.csv'),
            $ctx,
        ));

        $addImport('vendors', app(VendorsImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/vendors.csv'),
            $ctx,
        ));

        $addImport('items', app(ItemsImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/items.csv'),
            $ctx,
        ));

        $addImport('open_invoices', app(OpenInvoicesImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/open-invoices.csv'),
            $ctx,
        ));

        $addImport('open_bills', app(OpenBillsImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/open-bills.csv'),
            $ctx,
        ));

        $addImport('inventory_opening_balance', app(InventoryOpeningBalanceImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/inventory-opening.csv'),
            $ctx,
        ));

        $addImport('fixed_assets', app(FixedAssetsImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/fixed-assets.csv'),
            $ctx,
        ));

        $addImport('trial_balance', app(TrialBalanceImporter::class)->commit(
            self::fixture('quickbooks/opening-balance/trial-balance.csv'),
            $ctx,
        ));

        app(QuickBooksMigrationService::class)->finalize($run->fresh(), lockBooks: true);

        $company = $company->fresh();
        app()->instance('current_company', $company);

        return [
            'company' => self::companySummary($company),
            'migration_run' => self::migrationRunSummary($run->fresh()),
            'imports' => $imports,
            'accounts' => self::accounts($company),
            'contacts' => self::contacts($company),
            'journal' => self::journal($company),
            'documents' => self::documents($company),
            'applications' => self::applications($company),
            'inventory' => self::inventory($company),
            'assets' => self::assets($company),
            'trial_balance' => self::trialBalance($company, $conversionDate),
            'cash_basis' => self::cashBasis($company, CarbonImmutable::create(2026, 1, 1), $conversionDate),
            'aging' => self::aging($company, $conversionDate),
            'row_counts' => self::rowCounts($company),
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function quickBooksFullHistory(string $scenarioKey, string $format): array
    {
        $company = self::companyFor($scenarioKey, $format === 'iif' ? 'Oracle IIF History Co.' : 'Oracle CSV History Co.');
        $conversionDate = CarbonImmutable::create(2025, 12, 31);
        $run = self::migrationRun($company, DataMigrationMode::FullHistory, $conversionDate, [
            'current_step' => 6,
            'auto_create_accounts' => true,
            'link_contact_names' => true,
            'reconstruct_documents' => false,
        ]);

        $base = $format === 'iif' ? 'quickbooks/full-history-iif' : 'quickbooks/full-history-journal-csv';
        $accountTypesPath = $format === 'csv' ? self::fixture("{$base}/account-listing.csv") : null;

        $mainPaths = $format === 'iif'
            ? [
                self::fixture("{$base}/accounts.iif"),
                self::fixture("{$base}/transactions-2024.iif"),
                self::fixture("{$base}/transactions-2025.iif"),
                self::fixture("{$base}/transactions-overlap.iif"),
            ]
            : [
                self::fixture("{$base}/journal-2024.csv"),
                self::fixture("{$base}/journal-2025.csv"),
                self::fixture("{$base}/journal-overlap.csv"),
            ];

        $ctx = self::context($company, $run, $conversionDate, [
            'sourceFormat' => $format,
            'autoCreateAccounts' => true,
            'accountTypesPath' => $accountTypesPath,
        ]);

        $importer = app(GeneralLedgerReplayImporter::class);

        $imports = [];
        $imports[] = ['step' => 'main_replay', 'result' => self::importResult($importer->commit($mainPaths, $ctx))];
        $imports[] = ['step' => 'duplicate_replay', 'result' => self::importResult($importer->commit($mainPaths, $ctx))];

        $diagnosticsPath = self::fixture("{$base}/".($format === 'iif' ? 'transactions-diagnostics.iif' : 'journal-diagnostics.csv'));
        $diagnosticsCtx = self::context($company, $run, $conversionDate, [
            'sourceFormat' => $format,
            'autoCreateAccounts' => false,
            'accountTypesPath' => null,
        ]);
        $imports[] = ['step' => 'diagnostics_auto_create_off', 'result' => self::importResult($importer->commit($diagnosticsPath, $diagnosticsCtx))];

        // Full-history rejects a locked company. Lock after replay, then prove the
        // rejection leaves no new journal behind.
        $company->forceFill(['lock_date' => $conversionDate])->save();
        $company = $company->fresh();
        app()->instance('current_company', $company);

        $lockedPath = self::fixture("{$base}/".($format === 'iif' ? 'transactions-locked.iif' : 'journal-locked.csv'));
        $imports[] = ['step' => 'locked_company_rejection', 'result' => self::importResult($importer->commit($lockedPath, $diagnosticsCtx))];

        return [
            'company' => self::companySummary($company),
            'migration_run' => self::migrationRunSummary($run->fresh()),
            'source_format' => $format,
            'imports' => $imports,
            'accounts' => self::accounts($company),
            'contacts' => self::contacts($company),
            'journal' => self::journal($company),
            'documents' => self::documents($company),
            'applications' => self::applications($company),
            'inventory' => self::inventory($company),
            'assets' => self::assets($company),
            'trial_balance' => [
                '2024-12-31' => self::trialBalance($company, CarbonImmutable::create(2024, 12, 31)),
                '2025-12-31' => self::trialBalance($company, $conversionDate),
            ],
            'cash_basis' => [
                '2024' => self::cashBasis($company, CarbonImmutable::create(2024, 1, 1), CarbonImmutable::create(2024, 12, 31)),
                '2025' => self::cashBasis($company, CarbonImmutable::create(2025, 1, 1), $conversionDate),
            ],
            'aging' => self::aging($company, $conversionDate),
            'row_counts' => self::rowCounts($company),
        ];
    }

    /**
     * Full history with optional document reconstruction on, followed by the
     * independent open-invoice/open-bill steps, rollback and a re-import. The
     * open-document source reports deliberately exclude the replayed
     * transactions, so AR/AP is never counted twice.
     *
     * @return array<string, mixed>
     */
    private static function quickBooksFullHistoryReconstruction(string $key, string $format): array
    {
        $company = self::companyFor($key, 'Oracle Reconstruction Co.');
        $conversionDate = CarbonImmutable::create(2025, 12, 31);
        $historyStart = CarbonImmutable::create(2024, 1, 1);
        $run = self::migrationRun($company, DataMigrationMode::FullHistory, $conversionDate, [
            'current_step' => 9,
            'auto_create_accounts' => true,
            'link_contact_names' => true,
            'reconstruct_documents' => true,
            'history_start_date' => $historyStart,
        ]);
        $ctx = self::context($company, $run, $conversionDate, [
            'sourceFormat' => $format,
            'autoCreateAccounts' => true,
            'linkContactNames' => true,
            'reconstructDocuments' => true,
        ]);

        $imports = [];
        $addImport = function (string $step, ImportResult $result) use (&$imports): void {
            $imports[] = ['step' => $step, 'result' => self::importResult($result)];
        };

        $base = 'quickbooks/full-history-reconstruction';

        $addImport('chart_of_accounts', app(ChartOfAccountsImporter::class)->commit(
            self::fixture("{$base}/accounts.csv"),
            $ctx,
        ));

        $accountIds = Account::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->pluck('id', 'code');

        app(SystemAccountMapper::class)->commit($company, [
            'accounts_receivable' => (int) $accountIds['7003'],
            'accounts_payable' => (int) $accountIds['7004'],
            'undeposited_funds' => (int) $accountIds['7002'],
            'tax_payable' => (int) $accountIds['7005'],
            'opening_balance_equity' => (int) $accountIds['7090'],
        ]);

        $company = $company->fresh();
        app()->instance('current_company', $company);

        $addImport('customers', app(CustomersImporter::class)->commit(
            self::fixture("{$base}/customers.csv"),
            $ctx,
        ));
        $addImport('vendors', app(VendorsImporter::class)->commit(
            self::fixture("{$base}/vendors.csv"),
            $ctx,
        ));

        $importer = app(GeneralLedgerReplayImporter::class);
        $mainPaths = [
            self::fixture("{$base}/journal-2024.{$format}"),
            self::fixture("{$base}/journal-2025.{$format}"),
        ];

        $beforePreview = self::reconstructionRowCounts($company);
        $preview = self::importResult($importer->preview($mainPaths, $ctx));
        $afterPreview = self::reconstructionRowCounts($company);

        $replayResult = $importer->commit($mainPaths, $ctx);
        $addImport('general_ledger', $replayResult);

        $replay = [
            'result' => self::importResult($replayResult),
            'journal_totals' => self::journalTotals($company),
            'control_totals_cents' => self::controlTotals($company),
            'document_counts' => self::documentCounts($company),
            'documents' => self::documentRegister($company),
            'applications' => self::applications($company),
            'control_contacts' => self::backfillEvidence($company),
            'fallback_entries' => self::plainJournalEntries($company),
        ];

        $journalBeforeDuplicate = self::journalTotals($company);
        $documentsBeforeDuplicate = self::documentCounts($company);
        $applicationsBeforeDuplicate = self::applicationCounts($company);

        $duplicateResult = $importer->commit($mainPaths, $ctx);
        $addImport('duplicate_replay', $duplicateResult);

        $journalAfterDuplicate = self::journalTotals($company);
        $documentsAfterDuplicate = self::documentCounts($company);
        $applicationsAfterDuplicate = self::applicationCounts($company);

        $idempotency = [
            'result' => self::importResult($duplicateResult),
            'journal_before' => $journalBeforeDuplicate,
            'journal_after' => $journalAfterDuplicate,
            'document_counts_before' => $documentsBeforeDuplicate,
            'document_counts_after' => $documentsAfterDuplicate,
            'application_counts_before' => $applicationsBeforeDuplicate,
            'application_counts_after' => $applicationsAfterDuplicate,
            'unchanged' => $journalBeforeDuplicate === $journalAfterDuplicate
                && $documentsBeforeDuplicate === $documentsAfterDuplicate
                && $applicationsBeforeDuplicate === $applicationsAfterDuplicate,
        ];

        $openInvoiceResult = app(OpenInvoicesImporter::class)->commit(
            self::fixture("{$base}/open-invoices.csv"),
            $ctx,
        );
        $addImport('open_invoices', $openInvoiceResult);

        $openBillResult = app(OpenBillsImporter::class)->commit(
            self::fixture("{$base}/open-bills.csv"),
            $ctx,
        );
        $addImport('open_bills', $openBillResult);

        $openDocuments = self::openDocumentEvidence($company, $replayResult, $openInvoiceResult, $openBillResult);

        $afterOpenDocuments = [
            'journal_totals' => self::journalTotals($company),
            'document_counts' => self::documentCounts($company),
            'documents' => self::documentRegister($company),
            'applications' => self::applications($company),
            'trial_balance' => self::trialBalance($company, $conversionDate),
            'aging' => self::aging($company, $conversionDate),
            'row_counts' => self::reconstructionRowCounts($company),
        ];

        $removedEntries = app(QuickBooksMigrationService::class)->rollbackFullHistory($run->fresh());

        $rollback = [
            'removed_journal_entries' => $removedEntries,
            'journal_totals' => self::journalTotals($company),
            'document_counts' => self::documentCounts($company),
            'documents' => self::documentRegister($company),
            'applications' => self::applications($company),
            'trial_balance' => self::trialBalance($company, $conversionDate),
            'aging' => self::aging($company, $conversionDate),
            'row_counts' => self::reconstructionRowCounts($company),
            'control_totals_cents' => self::controlTotals($company),
        ];

        $reimportImporter = app(GeneralLedgerReplayImporter::class);
        $reimportResult = $reimportImporter->commit($mainPaths, $ctx);
        $addImport('general_ledger_after_rollback', $reimportResult);
        $reimportBackfill = self::backfillEvidence($company);
        $reimport = [
            'result' => self::importResult($reimportResult),
            'control_contacts' => $reimportBackfill,
            'journal_totals' => self::journalTotals($company),
            'document_counts' => self::documentCounts($company),
            'application_counts' => self::applicationCounts($company),
            'restored' => [
                'journal_totals' => self::journalTotals($company) === $afterOpenDocuments['journal_totals'],
                'document_counts' => self::documentCounts($company) === $afterOpenDocuments['document_counts'],
                'applications' => self::applications($company) === $afterOpenDocuments['applications'],
                'control_totals' => self::controlTotals($company) === $openDocuments['posted_control_cents'],
            ],
        ];

        $finalized = app(QuickBooksMigrationService::class)->finalize($run->fresh(), lockBooks: false);
        $company = $company->fresh();
        app()->instance('current_company', $company);

        // The explicit-lock branch needs a second, otherwise-unused company: a
        // full-history run's finalize() only locks when asked and a history start
        // date exists.
        $lockCompany = self::companyFor($key, 'Oracle Lock Choice Co.', 'lock');
        $lockRun = self::migrationRun($lockCompany, DataMigrationMode::FullHistory, $conversionDate, [
            'current_step' => 9,
            'history_start_date' => $historyStart,
        ]);
        $lockRun = app(QuickBooksMigrationService::class)->finalize($lockRun, lockBooks: true);

        $lockChoices = [
            'default_full_history' => [
                'mode' => self::enumValue($finalized->modeEnum()),
                'status' => self::enumValue($finalized->status),
                'history_start_date' => self::dateString($finalized->history_start_date),
                'lock_date' => self::dateString($company->lock_date),
            ],
            'explicit_lock_at_history_start' => [
                'mode' => self::enumValue($lockRun->modeEnum()),
                'status' => self::enumValue($lockRun->status),
                'history_start_date' => self::dateString($lockRun->history_start_date),
                'lock_date' => self::dateString($lockCompany->fresh()->lock_date),
            ],
        ];

        // The lock-choice company above is a separate tenant; restore the main
        // company before collecting the final report/aging evidence.
        app()->instance('current_company', $company);

        return [
            'company' => self::companySummary($company),
            'migration_run' => self::migrationRunSummary($finalized),
            'control_accounts' => self::controlAccountSummary($company),
            'imports' => $imports,
            'preview' => ['result' => $preview, 'before' => $beforePreview, 'after' => $afterPreview],
            'replay' => $replay,
            'idempotency' => $idempotency,
            'open_documents' => $openDocuments,
            'after_open_documents' => $afterOpenDocuments,
            'rollback' => $rollback,
            'reimport' => $reimport,
            'lock_choices' => $lockChoices,
            'accounts' => self::accounts($company),
            'contacts' => self::contacts($company),
            'journal' => self::journal($company),
            'documents' => self::documents($company),
            'document_register' => self::documentRegister($company),
            'document_counts' => self::documentCounts($company),
            'applications' => self::applications($company),
            'trial_balance' => self::trialBalance($company, $conversionDate),
            'cash_basis' => ['2025' => self::cashBasis($company, CarbonImmutable::create(2025, 1, 1), $conversionDate)],
            'aging' => self::aging($company, $conversionDate),
            'row_counts' => self::reconstructionRowCounts($company),
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function usCompanyDefaults(): array
    {
        $user = User::factory()->create([
            'name' => 'Oracle Runner',
            'email' => 'oracle+company-defaults-us@lineledger.test',
        ]);

        Auth::login($user);

        $company = app(CreateCompany::class)->handle(
            user: $user,
            name: 'Cedar Ridge Trading',
            country: Country::UnitedStates,
            regionCode: 'WA',
        );

        app()->instance('current_company', $company);

        $accounts = Account::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->orderBy('code')
            ->get()
            ->map(fn (Account $account): array => [
                'code' => $account->code,
                'name' => $account->name,
                'type' => $account->type->value,
                'subtype' => $account->subtype->value,
                'normal_balance' => $account->normal_balance->value,
                'is_system' => (bool) $account->is_system,
                'description' => $account->description,
                'parent_code' => $account->parent?->code,
            ])
            ->all();

        $terms = PaymentTerm::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->orderBy('days')
            ->orderBy('name')
            ->get()
            ->map(fn (PaymentTerm $term): array => [
                'name' => $term->name,
                'days' => (int) $term->days,
                'is_active' => (bool) $term->is_active,
            ])
            ->all();

        $methods = PaymentMethod::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->orderBy('id')
            ->get()
            ->map(fn (PaymentMethod $method): array => [
                'name' => $method->name,
                'is_cheque' => (bool) $method->is_cheque,
                'is_card' => (bool) $method->is_card,
                'is_active' => (bool) $method->is_active,
            ])
            ->all();

        $agencies = TaxAgency::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->orderBy('id')
            ->get()
            ->map(fn (TaxAgency $agency): array => [
                'name' => $agency->name,
                'registration_number' => $agency->registration_number,
                'payable_account_code' => $agency->payableAccount?->code,
                'is_active' => (bool) $agency->is_active,
            ])
            ->all();

        $codes = TaxCode::withoutGlobalScopes()
            ->where('company_id', $company->id)
            ->orderBy('id')
            ->get()
            ->map(fn (TaxCode $code): array => [
                'code' => $code->code,
                'name' => $code->name,
                'rate_basis_points' => (int) $code->rate_basis_points,
                'is_recoverable' => (bool) $code->is_recoverable,
                'applies_to' => $code->applies_to?->value,
                'agency' => $code->agency?->name,
                'is_active' => (bool) $code->is_active,
            ])
            ->all();

        return [
            'company' => [
                'name' => $company->name,
                'slug' => $company->slug,
                'address_country' => $company->address_country,
                'address_region' => $company->address_region,
                'currency_code' => $company->currency_code,
                'fiscal_year_start_month' => (int) $company->fiscal_year_start_month,
                'timezone' => $company->timezone,
                'is_personal' => (bool) $company->is_personal,
                'onboarding' => data_get($company->settings, 'onboarding'),
            ],
            'accounts' => $accounts,
            'payment_terms' => $terms,
            'payment_methods' => $methods,
            'tax_agencies' => $agencies,
            'tax_codes' => $codes,
            'inventory_defaults' => [
                'inventory_asset_account_code' => $company->default_inventory_asset_account_id
                    ? Account::withoutGlobalScopes()->whereKey($company->default_inventory_asset_account_id)->value('code')
                    : null,
                'cogs_account_code' => $company->default_cogs_account_id
                    ? Account::withoutGlobalScopes()->whereKey($company->default_cogs_account_id)->value('code')
                    : null,
            ],
            'capabilities' => [
                JurisdictionCapability::Form1099->value => $company->supports(JurisdictionCapability::Form1099),
                JurisdictionCapability::Vendor1099Tracking->value => $company->supports(JurisdictionCapability::Vendor1099Tracking),
            ],
        ];
    }

    private static function us1099(): array
    {
        $company = Company::factory()->forCountry(Country::UnitedStates)->create();
        app()->instance('current_company', $company);
        $bank = Account::query()->where('subtype', AccountSubtype::Bank->value)->orderBy('code')->firstOrFail();
        $card = Account::query()->where('subtype', AccountSubtype::CreditCard->value)->orderBy('code')->firstOrFail();
        $method = PaymentMethod::create(['company_id' => $company->id, 'name' => 'Oracle Pay App', 'is_card' => true]);
        $vendors = [
            'At threshold' => [true, true, '00-0000001'],
            'Below threshold' => [true, true, null],
            'Over threshold' => [true, true, '00-0000002'],
            'Unflagged' => [true, false, null],
            'Non-vendor' => [false, true, null],
            'Zero payments' => [true, true, null],
        ];
        $contacts = [];
        foreach ($vendors as $name => [$vendor, $track, $tax]) {
            $contacts[$name] = Contact::create([
                'company_id' => $company->id, 'display_name' => $name, 'is_vendor' => $vendor, 'is_customer' => ! $vendor,
                'track_1099' => $track, 'tax_number' => $tax,
            ]);
        }
        $payments = [
            ['At threshold', 'bill', '2025-01-01', 60000],
            ['Below threshold', 'cheque', '2025-12-31', 59999],
            ['Over threshold', 'expense', '2025-12-31', 60001],
            ['At threshold', 'bill', '2026-01-01', 100000, 'bank', 110000],
            ['At threshold', 'expense', '2026-12-31', 49000, 'bank', 50000],
            ['At threshold', 'cheque', '2026-12-31', 40000],
            ['Below threshold', 'bill', '2026-03-01', 199999],
            ['Over threshold', 'expense', '2026-04-01', 200001],
            ['Below threshold', 'bill', '2026-05-01', 111, 'card'],
            ['Below threshold', 'bill', '2026-05-01', 222, 'app'],
            ['Below threshold', 'expense', '2026-05-01', 333, 'card'],
            ['Below threshold', 'expense', '2026-05-01', 444, 'app'],
            ['Below threshold', 'cheque', '2026-05-01', 555, 'bank', null, 'void'],
            ['Below threshold', 'bill', '2026-05-01', 666, 'bank', null, 'draft'],
            ['Below threshold', 'expense', '2026-05-01', 777, 'bank', null, 'deleted'],
            ['Unflagged', 'cheque', '2026-05-01', 999999],
            ['Non-vendor', 'cheque', '2026-05-01', 999999],
        ];
        foreach ($payments as $index => $payment) {
            [$name, $kind, $date, $cents] = $payment;
            $funding = $payment[4] ?? 'bank';
            $home = $payment[5] ?? null;
            $status = $payment[6] ?? 'posted';
            $account = $funding === 'card' ? $card : $bank;
            $paymentMethod = $funding === 'app' ? $method->id : null;
            $contact = $contacts[$name];
            $common = [
                'company_id' => $company->id, 'amount_cents' => $cents, 'home_amount_cents' => $home,
                'status' => $status === 'deleted' ? 'posted' : $status,
            ];
            $record = match ($kind) {
                'bill' => BillPayment::create($common + [
                    'contact_id' => $contact->id, 'paid_from_account_id' => $account->id, 'payment_method_id' => $paymentMethod,
                    'payment_no' => 'ORACLE-'.($index + 1), 'payment_date' => $date,
                ]),
                'cheque' => Cheque::create($common + [
                    'payee_contact_id' => $contact->id, 'payee_name' => $name, 'bank_account_id' => $account->id,
                    'cheque_no' => 'ORACLE-'.($index + 1), 'cheque_date' => $date,
                ]),
                'expense' => Expense::create($common + [
                    'payee_contact_id' => $contact->id, 'payee_name' => $name, 'payment_account_id' => $account->id,
                    'payment_method_id' => $paymentMethod, 'expense_date' => $date,
                ]),
            };
            if ($status === 'deleted') {
                $record->delete();
            }
        }
        $reports = [];
        foreach ([2025, 2026, 2027] as $year) {
            $page = \Livewire\Livewire::new('pages::reports.form-1099');
            $page->company = $company;
            $page->year = $year;
            $omitID = fn (array $row) => array_diff_key($row, ['contact_id' => true]);
            $fileable = array_map($omitID, $page->rows());
            $page->showAll = true;
            $reports[$year] = [
                'threshold_cents' => Form1099Threshold::centsFor($year),
                'threshold_published' => Form1099Threshold::isPublished($year),
                'rows' => array_map($omitID, $page->rows()), 'fileable' => $fileable,
            ];
        }

        return ['vendors' => $vendors, 'payments' => $payments, 'reports' => $reports];
    }

    private static function staffReports(): array
    {
        $scenario = app(ScenarioBuilder::class)->buildThreeYearScenario(perYear: 10);
        $company = $scenario->company;
        app()->instance('current_company', $company);

        $start = CarbonImmutable::parse('2025-01-15');
        $end = CarbonImmutable::parse('2025-12-31');
        $account = Account::query()->where('code', '4000')->sole();
        $calculator = app(ReportCalculator::class);
        $all = $calculator->generalLedgerAllAccountsPaginated($start, $end, 25);
        $single = $calculator->generalLedgerPaginated($account, $start, $end, 25);
        $transactions = \Livewire\Livewire::new('pages::reports.transactions');
        $transactions->company = $company;
        $transactions->startDate = $start->toDateString();
        $transactions->endDate = $end->toDateString();
        $transactions->groupBy = 'month';
        $rows = (new \ReflectionMethod($transactions, 'exportRows'))->invoke($transactions);
        $transactionRows = iterator_to_array($rows, false);
        unset($all['paginator'], $single['paginator']);

        $customerDetail = \Livewire\Livewire::new('pages::reports.sales-by-customer-detail');
        $customerDetail->company = $company;
        $customerDetail->startDate = $start->toDateString();
        $customerDetail->endDate = $end->toDateString();
        $rep = Contact::query()->where('display_name', 'Customer 1')->sole();
        $repInvoice = Invoice::query()->whereBetween('invoice_date', [$start, $end])->orderBy('invoice_no')->firstOrFail();
        $repInvoice->forceFill(['sales_rep_id' => $rep->id])->save();
        $sales = app(SalesPurchaseReportBuilder::class);
        $withoutKey = static fn (array $row): array => array_diff_key($row, ['key' => true]);
        $summary = fn (string $group) => $sales->salesByDimension($company, $start, $end, $group);
        $purchases = fn (string $group) => $sales->purchasesByDimension($company, $start, $end, $group)->map($withoutKey);
        $cashFlow = $calculator->cashFlow($company, $start, $end, comparison: true);
        $forecast = app(CashflowForecaster::class)->forecast($company, 'week', asOf: CarbonImmutable::parse('2025-02-01'), floorCents: 1200000);
        $cashOnHand = \Livewire\Livewire::new('pages::reports.cash-on-hand');
        $cashOnHand->company = $company;
        $cashOnHand->asOf = $end->toDateString();
        $income = \Livewire\Livewire::new('pages::reports.income-statement');
        $income->company = $company;
        $income->startDate = $start->toDateString();
        $income->endDate = $end->toDateString();
        $income->comparisonBasis = 'prior_year';
        $incomeAccrual = $income->report();
        $income->reportBasis = 'cash';
        $incomeCash = $income->report();
        $nonprofitStatements = self::nonprofitStatementEvidence($company, $start, $end);
        $profit = \Livewire\Livewire::new('pages::reports.profit-insights');
        $profit->company = $company;
        $profit->startDate = $start->toDateString();
        $profit->endDate = $end->toDateString();
        $profit->comparisonBasis = 'prior_year';
        $insights = $profit->insights();
        foreach (['customer_movers', 'vendor_movers'] as $key) {
            $insights[$key] = $insights[$key]->map(fn ($row) => [
                'label' => $row->label, 'current' => $row->amountCents,
                'prior' => $row->priorAmountCents, 'change' => $row->changeCents(),
            ]);
        }
        $aging = [];
        foreach (['ar', 'ap'] as $kind) {
            $page = \Livewire\Livewire::new('pages::reports.'.$kind.'-aging');
            $page->company = $company;
            $page->asOf = $end->toDateString();
            $page->excludeUnappliedCredits = false;
            $summaryReport = $page->report();
            $summaryReport['rows'] = array_map(fn (array $row) => array_diff_key($row, ['contact_id' => true]), $summaryReport['rows']);
            $detailReport = $page->detailReport();
            foreach ($detailReport['buckets'] as &$bucket) {
                $bucket['rows'] = array_map(fn (array $row) => array_diff_key($row, ['doc_id' => true, 'contact_id' => true]), $bucket['rows']);
            }
            unset($bucket);
            $detailReport['adjustments'] = array_map(fn (array $row) => array_diff_key($row, ['contact_id' => true]), $detailReport['adjustments']);
            $aging[$kind] = ['summary' => $summaryReport, 'detail' => $detailReport];
        }
        $open = [];
        foreach (['open-invoices', 'open-bills'] as $key) {
            $page = \Livewire\Livewire::new('pages::reports.'.$key);
            $page->company = $company;
            $page->asOf = $end->toDateString();
            $report = $page->report();
            $report['rows'] = array_map(fn (array $row) => array_diff_key($row, ['id' => true, 'contact_id' => true]), $report['rows']);
            $open[$key] = $report;
        }
        // ScenarioBuilder supplies Faker-generated profile fields; pin the
        // contact-list columns so the report snapshot is reproducible.
        foreach (Contact::query()->get() as $contact) {
            $slug = strtolower(str_replace(' ', '-', $contact->display_name));
            $contact->forceFill([
                'company_name' => $contact->display_name.' Co.',
                'email' => $slug.'@example.test',
                'phone' => '555-0100',
                'mobile' => null,
            ])->save();
        }
        $lists = [];
        foreach (['account-list', 'customer-contact-list', 'vendor-contact-list'] as $key) {
            $page = \Livewire\Livewire::new('pages::reports.'.$key);
            $page->company = $company;
            if ($key === 'account-list') {
                $page->asOf = $end->toDateString();
            }
            $lists[$key] = array_map(fn (array $row) => array_diff_key($row, ['id' => true]), $page->rows());
        }

        $reports = [
            'range' => ['start' => $start->toDateString(), 'end' => $end->toDateString()],
            'account_code' => $account->code,
            'general_ledger' => $all,
            'single_account' => $single,
            'transactions' => $transactionRows,
            'sales_rep_fixture' => ['name' => $rep->display_name, 'invoice' => $repInvoice->invoice_no],
            'sales_by_customer' => $summary('contact')->map($withoutKey),
            'sales_by_item' => $summary('item')->map($withoutKey),
            'sales_by_rep' => $summary('sales_rep')->map($withoutKey),
            'sales_by_customer_detail' => $customerDetail->rows()->map(fn (array $row) => array_diff_key($row, ['contact_id' => true])),
            'sales_by_rep_detail' => $sales->salesByRepDetail($company, $start, $end, $rep->id)->map(fn ($row) => [
                'account_code' => $row->accountCode, 'account_name' => $row->accountName,
                'date' => $row->docDate, 'type' => $row->docType, 'no' => $row->docNo,
                'contact' => $row->contact, 'amount_cents' => $row->amountCents,
            ]),
            'purchases_by_vendor' => $purchases('contact'),
            'purchases_by_item' => $purchases('item'),
            'cash_flow' => self::statementEvidence($cashFlow),
            'cash_forecast' => $forecast,
            'cash_on_hand' => array_map(fn (array $row) => array_diff_key($row, ['id' => true]), $cashOnHand->rows()),
            'income_accrual' => self::statementEvidence($incomeAccrual),
            'income_cash' => self::statementEvidence($incomeCash),
            'profit_insights' => $insights,
            'net_asset_roll_forward' => $calculator->netAssetRollForward($company, $start, $end),
            'aging' => $aging,
            'open_documents' => $open,
            'inventory_reports' => self::inventoryReportEvidence($company, $end),
            'budgets' => self::budgetReportEvidence($company, $start, $end),
            'supporting_reports' => self::supportingReportEvidence($company, $start, $end),
            'payroll_register' => self::payrollReportEvidence($company),
            'sales_tax' => self::salesTaxEvidence($company, $start, $end),
            'lists' => $lists,
            'nonprofit_statements' => $nonprofitStatements,
            'audit_log' => self::auditReportEvidence(),
            'nonprofit_reports' => self::nonprofitReportEvidence(),
        ];

        // Laravel reports contain Collections and quantities typed as float
        // even when their wire representation is an integer.
        return json_decode(json_encode($reports, JSON_THROW_ON_ERROR), true, flags: JSON_THROW_ON_ERROR);
    }


    /**
     * Membership and fundraising report evidence for the five reports that were
     * blocked on the nonprofit schema. Each company is synthetic, isolated and
     * uses the production save/post pipeline so the golden captures the same
     * rounding, ordering and label rules as the pages.
     */
    private static function nonprofitReportEvidence(): array
    {
        $previousCompany = app()->has('current_company') ? app('current_company') : null;
        $previousAuth = Auth::user();
        $previousNow = CarbonImmutable::getTestNow();
        $start = CarbonImmutable::parse('2025-01-01');
        $end = CarbonImmutable::parse('2025-12-31');

        // Fundraising company: deferral method, donations by donor and grants.
        $fundraising = Company::factory()->forCountry(Country::UnitedStates)->create([
            'organization_type' => OrganizationType::NonProfit,
            'features_fundraising' => true,
            'features_membership' => false,
            'features_funds' => false,
            'contribution_method' => 'deferral',
        ]);
        $owner = User::factory()->create();
        $fundraising->members()->attach($owner, ['role' => 'owner']);
        Auth::login($owner);
        app()->instance('current_company', $fundraising);
        app(EnsureFundraisingAccounts::class)->handle($fundraising);

        $bank = Account::query()->where('subtype', AccountSubtype::Bank->value)->orderBy('code')->firstOrFail();
        $donationRevenue = Account::query()->where('type', AccountType::Income->value)
            ->where('name', 'like', '%Donation%')->orderBy('code')->firstOrFail();
        $grantRevenue = Account::query()->where('type', AccountType::Income->value)
            ->where('name', 'like', '%Grant%')->orderBy('code')->firstOrFail();
        $deferred = Account::query()->where('name', 'like', '%Deferred%')->orderBy('code')->firstOrFail();

        $alice = Contact::factory()->create(['display_name' => 'Oracle Donor Alice']);
        $bob = Contact::factory()->create(['display_name' => 'Oracle Donor Bob']);
        $postDonation = function (int $cents, ?int $contactId, string $date) use ($bank, $donationRevenue): void {
            $donation = app(SaveDonation::class)->handle([
                'contact_id' => $contactId,
                'donation_date' => $date,
                'amount_cents' => $cents,
                'deposit_to_account_id' => $bank->id,
                'revenue_account_id' => $donationRevenue->id,
            ]);
            app(DonationPoster::class)->post($donation);
        };
        $postDonation(10000, $alice->id, '2025-03-01');
        $postDonation(5000, $alice->id, '2025-04-01');
        $postDonation(20000, $bob->id, '2025-05-01');
        $postDonation(2000, null, '2025-06-01');

        $operating = app(SaveGrant::class)->handle([
            'name' => 'Oracle Operating Grant',
            'award_amount_cents' => 100000,
            'is_restricted' => true,
            'deposit_to_account_id' => $bank->id,
            'deferred_account_id' => $deferred->id,
            'revenue_account_id' => $grantRevenue->id,
            'period_start' => '2025-01-01',
            'period_end' => '2025-12-31',
        ]);
        app(GrantPoster::class)->postAward($operating);
        app(RecognizeDeferredContribution::class)->recognize($operating->fresh(), 30000, '2025-04-01');
        $completed = app(SaveGrant::class)->handle([
            'name' => 'Oracle Completed Grant',
            'award_amount_cents' => 40000,
            'is_restricted' => true,
            'deposit_to_account_id' => $bank->id,
            'deferred_account_id' => $deferred->id,
            'revenue_account_id' => $grantRevenue->id,
            'period_start' => '2025-01-01',
            'period_end' => '2025-06-30',
        ]);
        app(GrantPoster::class)->postAward($completed);
        app(RecognizeDeferredContribution::class)->recognize($completed->fresh(), 40000, '2025-06-30');
        app(SaveGrant::class)->handle([
            'name' => 'Oracle Draft Grant',
            'award_amount_cents' => 5000,
            'is_restricted' => true,
            'deposit_to_account_id' => $bank->id,
            'deferred_account_id' => $deferred->id,
            'revenue_account_id' => $grantRevenue->id,
        ]);

        $calculator = app(FundraisingReportCalculator::class);
        $donationsByDonor = $calculator->donationsByDonor($fundraising, $start, $end)->all();
        $grantsSummary = $calculator->grantsSummary($fundraising)->all();

        // Restricted-fund company: donations grouped by fund.
        $fundCompany = Company::factory()->forCountry(Country::UnitedStates)->create([
            'organization_type' => OrganizationType::NonProfit,
            'features_fundraising' => true,
            'features_funds' => true,
            'contribution_method' => 'restricted_fund',
        ]);
        $fundCompany->members()->attach($owner, ['role' => 'owner']);
        app()->instance('current_company', $fundCompany);
        app(EnsureFundraisingAccounts::class)->handle($fundCompany);
        $fundBank = Account::query()->where('subtype', AccountSubtype::Bank->value)->orderBy('code')->firstOrFail();
        $fundRevenue = Account::query()->where('type', AccountType::Income->value)
            ->where('name', 'like', '%Donation%')->orderBy('code')->firstOrFail();
        $building = Fund::create(['name' => 'Oracle Building Fund', 'fund_type' => 'restricted', 'is_active' => true]);
        $program = Fund::create(['name' => 'Oracle Program Fund', 'fund_type' => 'restricted', 'is_active' => true]);
        $postFundDonation = function (int $cents, Fund $fund, string $date) use ($fundBank, $fundRevenue): void {
            $donation = app(SaveDonation::class)->handle([
                'donation_date' => $date,
                'amount_cents' => $cents,
                'deposit_to_account_id' => $fundBank->id,
                'revenue_account_id' => $fundRevenue->id,
                'is_restricted' => true,
                'fund_id' => $fund->id,
            ]);
            app(DonationPoster::class)->post($donation);
        };
        $postFundDonation(30000, $building, '2025-03-01');
        $postFundDonation(12000, $program, '2025-04-01');
        $postFundDonation(8000, $building, '2025-05-01');
        $donationsByFund = $calculator->donationsByFund($fundCompany, $start, $end)->all();

        // Membership company: two levels, posted dues, one auto-renew member.
        $membership = Company::factory()->forCountry(Country::UnitedStates)->create([
            'organization_type' => OrganizationType::NonProfit,
            'features_membership' => true,
        ]);
        $membership->members()->attach($owner, ['role' => 'owner']);
        app()->instance('current_company', $membership);
        $income = Account::query()->where('type', AccountType::Income->value)->orderBy('code')->firstOrFail();
        $individual = app(SaveMembershipLevel::class)->handle([
            'name' => 'Oracle Individual',
            'default_dues_cents' => 10000,
            'billing_frequency' => 'annual',
            'revenue_account_id' => $income->id,
        ]);
        $family = app(SaveMembershipLevel::class)->handle([
            'name' => 'Oracle Family',
            'default_dues_cents' => 25000,
            'billing_frequency' => 'annual',
            'revenue_account_id' => $income->id,
        ]);
        $carol = Contact::factory()->create(['display_name' => 'Oracle Member Carol']);
        $dana = Contact::factory()->create(['display_name' => 'Oracle Member Dana']);
        $carolMember = app(SaveMember::class)->handle([
            'contact_id' => $carol->id,
            'membership_level_id' => $individual->id,
            'joined_on' => '2025-01-01',
            'started_on' => '2025-01-01',
            'auto_renew' => true,
        ]);
        $danaMember = app(SaveMember::class)->handle([
            'contact_id' => $dana->id,
            'membership_level_id' => $family->id,
            'joined_on' => '2025-02-01',
            'started_on' => '2025-02-01',
            'auto_renew' => false,
        ]);
        CarbonImmutable::setTestNow(CarbonImmutable::parse('2025-03-01 12:00:00'));
        app(BillMemberDues::class)->handle($carolMember, ['post' => true]);
        CarbonImmutable::setTestNow(CarbonImmutable::parse('2025-04-01 12:00:00'));
        app(BillMemberDues::class)->handle($danaMember, ['post' => true]);
        // Freeze the roster date so derived statuses are stable in the golden.
        CarbonImmutable::setTestNow(CarbonImmutable::parse('2025-06-15 12:00:00'));

        $rosterPage = \Livewire\Livewire::new('pages::reports.membership-roster');
        $rosterPage->company = $membership;
        $rosterPage->activeOnly = true;
        $exportRows = (new \ReflectionMethod($rosterPage, 'exportRows'))->invoke($rosterPage);
        $revenuePage = \Livewire\Livewire::new('pages::reports.membership-revenue-by-level');
        $revenuePage->company = $membership;
        $revenuePage->from = $start->toDateString();
        $revenuePage->to = $end->toDateString();
        $revenue = $revenuePage->rows();

        CarbonImmutable::setTestNow($previousNow);
        Auth::logout();
        if ($previousCompany !== null) {
            app()->instance('current_company', $previousCompany);
        } else {
            app()->forgetInstance('current_company');
        }
        if ($previousAuth !== null) {
            Auth::login($previousAuth);
        }

        return [
            'range' => ['start' => $start->toDateString(), 'end' => $end->toDateString()],
            'member_numbers' => [$carolMember->member_no, $danaMember->member_no],
            'donations_by_donor' => $donationsByDonor,
            'donations_by_fund' => $donationsByFund,
            'grants_summary' => $grantsSummary,
            'membership_roster' => $exportRows,
            'membership_revenue_by_level' => $revenue,
        ];
    }

    private static function nonprofitStatementEvidence(Company $company, CarbonImmutable $start, CarbonImmutable $end): array
    {
        $company = clone $company;
        $company->organization_type = OrganizationType::NonProfit;
        $operations = \Livewire\Livewire::new('pages::reports.statement-of-operations');
        $operations->company = $company;
        $operations->startDate = $start->toDateString();
        $operations->endDate = $end->toDateString();
        $operations->comparisonBasis = 'prior_year';
        $position = \Livewire\Livewire::new('pages::reports.statement-of-financial-position');
        $position->company = $company;
        $position->asOf = $end->toDateString();
        $report = $position->report();
        foreach (['assets', 'liabilities', 'equity'] as $bucket) {
            $report[$bucket] = collect($report[$bucket])->flatMap(fn (array $group) => collect($group['blocks'])
                ->flatMap(fn (array $block) => $block['rows']))->map(fn (array $row) => array_diff_key($row, [
                    'id' => true, 'section_id' => true, 'prior' => true,
                ]))->sortBy('code')->values()->all();
        }
        $labels = StatementLabels::for($company);

        return [
            'operations' => self::statementEvidence($operations->report()),
            'position' => array_filter($report, fn (string $key) => ! str_starts_with($key, 'prior_'), ARRAY_FILTER_USE_KEY),
            'labels' => ['equity' => $labels->equityHeading(), 'net_income' => $labels->netIncome(),
                'total_le' => $labels->totalLiabilitiesAndEquity()],
        ];
    }

    private static function auditReportEvidence(): array
    {
        $company = Company::factory()->forCountry(Country::UnitedStates)->create();
        $previousCompany = app('current_company');
        app()->instance('current_company', $company);
        $contact = Contact::withoutEvents(fn () => Contact::create([
            'company_id' => $company->id, 'display_name' => 'Oracle Audited Contact', 'is_customer' => true,
        ]));
        $previous = CarbonImmutable::getTestNow();
        $firstSequence = null;
        try {
            foreach (['2026-03-04 20:00:00', '2026-03-05 20:00:00'] as $i => $date) {
                CarbonImmutable::setTestNow(CarbonImmutable::parse($date, 'UTC'));
                $entry = app(AccountingAuditRecorder::class)->record($company->id, AuditAction::ContactUpdated, $contact,
                    ['change' => $i === 0 ? 'Other audit entry' : 'Oracle audit entry']);
                $firstSequence ??= (int) $entry->sequence;
                SecurityLog::create([
                    'company_id' => $company->id, 'recorded_at' => $date, 'event' => SecurityEvent::LoginFailed,
                    'ip_address' => $i === 0 ? '192.0.2.4' : '192.0.2.5',
                ]);
            }
        } finally {
            CarbonImmutable::setTestNow($previous);
        }
        $page = \Livewire\Livewire::new('pages::reports.audit-log');
        $page->company = $company;
        $page->startDate = $page->endDate = '2026-03-05';
        $page->actionFilter = AuditAction::ContactUpdated->value;
        $page->eventFilter = SecurityEvent::LoginFailed->value;
        $page->search = 'Oracle';
        $accounting = $page->accountingEntries()->getCollection()->map(fn ($row) => [
            'date' => $row->recorded_at->toDateString(), 'sequence' => (int) $row->sequence - $firstSequence + 1,
            'event' => $row->action->value, 'payload' => $row->payload,
        ])->all();
        $page->search = '192.0.2';
        $security = $page->securityEntries()->getCollection()->map(fn ($row) => [
            'date' => $row->recorded_at->toDateString(), 'event' => $row->event->value, 'ip' => $row->ip_address,
        ])->all();
        $page->verifyChain();
        app()->instance('current_company', $previousCompany);

        return ['accounting' => $accounting, 'security' => $security, 'chain_ok' => $page->verifyStatus === 'ok'];
    }

    private static function payrollReportEvidence(Company $company): array
    {
        $employee = Contact::create(['company_id' => $company->id, 'display_name' => 'Oracle Employee', 'is_employee' => true]);
        $profile = EmployeePayrollProfile::factory()->create(['company_id' => $company->id, 'contact_id' => $employee->id]);
        foreach (['posted', 'paid', 'draft'] as $i => $status) {
            $run = PayRun::create([
                'company_id' => $company->id, 'run_no' => 'ORACLE-'.($i + 1), 'status' => $status,
                'period_start_date' => '2025-06-01', 'period_end_date' => '2025-06-14', 'pay_date' => '2025-06-'.(20 + $i),
            ]);
            $line = $run->lines()->create([
                'company_id' => $company->id, 'contact_id' => $employee->id, 'employee_payroll_profile_id' => $profile->id,
                'province_of_employment' => 'NY', 'pay_basis' => 'salary', 'gross_cents' => 123456, 'net_cents' => 123333,
            ]);
            $line->deductions()->create([
                'company_id' => $company->id, 'code' => 'union', 'name' => 'Union', 'amount_cents' => 123,
            ]);
        }
        $start = CarbonImmutable::parse('2025-01-01');
        $end = CarbonImmutable::parse('2025-12-31');
        $register = app(PayrollRegisterCalculator::class);
        $omit = fn (array $row) => array_diff_key($row, ['cpp_cents' => true, 'ei_cents' => true]);

        return ['rows' => array_map($omit, $register->rows($company, $start, $end)),
            'totals' => $omit($register->summary($company, $start, $end))];
    }

    private static function supportingReportEvidence(Company $company, CarbonImmutable $start, CarbonImmutable $end): array
    {
        $vendor = Contact::create(['company_id' => $company->id, 'display_name' => 'Oracle statement vendor', 'is_vendor' => true]);
        $customer = Contact::create(['company_id' => $company->id, 'display_name' => 'Oracle statement customer', 'is_customer' => true]);
        $entries = [
            ['ORACLE-AP-OPEN', '2025-01-10', true, [[AccountSubtype::AccountsPayable, 'vendor', 0, 100], [AccountSubtype::Bank, null, 100, 0]]],
            ['ORACLE-AP-PAY', '2025-02-01', true, [[AccountSubtype::AccountsPayable, 'vendor', 90, 0], [AccountSubtype::Bank, null, 0, 90]]],
            ['ORACLE-AR-OPEN', '2025-01-10', true, [[AccountSubtype::AccountsReceivable, 'customer', 105, 0], [AccountSubtype::Bank, null, 0, 105]]],
            ['ORACLE-AR-PAY', '2025-02-01', true, [[AccountSubtype::AccountsReceivable, 'customer', 0, 65], [AccountSubtype::Bank, null, 65, 0]]],
            ['ORACLE-AR-UNKNOWN', '2025-02-01', true, [[AccountSubtype::AccountsReceivable, null, 53, 0], [AccountSubtype::Bank, null, 0, 53]]],
            ['ORACLE-AR-DRAFT', '2025-02-01', false, [[AccountSubtype::AccountsReceivable, null, 424, 0], [AccountSubtype::Bank, null, 0, 424]]],
        ];
        $accounts = [];
        foreach ([AccountSubtype::AccountsPayable, AccountSubtype::AccountsReceivable, AccountSubtype::Bank] as $subtype) {
            $accounts[$subtype->value] = Account::query()->where('subtype', $subtype->value)->orderBy('code')->firstOrFail();
        }
        $records = [];
        foreach ($entries as [$number, $date, $posted, $lines]) {
            $entry = JournalEntry::create([
                'company_id' => $company->id, 'entry_no' => $number, 'entry_date' => $date, 'is_posted' => $posted, 'memo' => $number,
            ]);
            $record = ['number' => $number, 'date' => $date, 'posted' => $posted, 'lines' => []];
            foreach ($lines as $i => [$subtype, $party, $debit, $credit]) {
                $account = $accounts[$subtype->value];
                $entry->lines()->create(['account_id' => $account->id, 'line_order' => $i, 'contact_id' => match ($party) {
                    'customer' => $customer->id,
                    'vendor' => $vendor->id,
                    default => null,
                }, 'debit_cents' => $debit, 'credit_cents' => $credit, 'is_posted' => $posted]);
                $record['lines'][] = ['account' => $account->code, 'party' => $party, 'debit' => $debit, 'credit' => $credit];
            }
            $records[] = $record;
        }
        $statementBuilder = app(ContactStatementBuilder::class);
        $statements = [];
        foreach (['ar' => [$customer, AccountSubtype::AccountsReceivable], 'ap' => [$vendor, AccountSubtype::AccountsPayable]] as $key => [$contact, $subtype]) {
            $statement = $statementBuilder->build($company, $contact, $subtype, $start, $end);
            $statement['lines'] = array_map(fn (array $line) => array_diff_key($line, array_flip(['route_name', 'route_param', 'route_value'])), $statement['lines']);
            $statements[$key] = $statement;
        }
        $activity = array_map(
            fn (array $row) => array_diff_key($row, array_flip(['contact_id', 'entry_id', 'url'])),
            iterator_to_array(app(VendorActivityBuilder::class)->rows($company, $start, $end, $vendor->id), false),
        );
        $page = \Livewire\Livewire::new('pages::reports.unattributed-ar');
        $page->company = $company;
        $page->search = 'ORACLE-AR';

        return [
            'entries' => $records, 'contact_statements' => $statements, 'vendor_activity' => $activity,
            'unattributed_ar' => [
                'lines' => $page->lines()->map(fn ($line) => array_diff_key((array) $line, ['id' => true])),
                'net' => $page->totalUnattributed(),
            ],
        ];
    }

    private static function budgetReportEvidence(Company $company, CarbonImmutable $start, CarbonImmutable $end): array
    {
        $budget = Budget::create(['company_id' => $company->id, 'name' => 'Oracle 2025', 'fiscal_year' => 2025]);
        $lines = [
            '4000' => ['month_1_cents' => 23456, 'month_2_cents' => 123456, 'month_12_cents' => 654321],
            '6000' => ['month_1_cents' => 11223, 'month_2_cents' => 44556, 'month_12_cents' => -123],
        ];
        foreach ($lines as $code => $months) {
            $account = Account::query()->where('code', (string) $code)->sole();
            $budget->lines()->create(['company_id' => $company->id, 'account_id' => $account->id, ...$months]);
        }
        $outputs = [];
        foreach (['budget-vs-actual', 'budget-overview', 'budget-vs-actual-by-month'] as $key) {
            $page = \Livewire\Livewire::new('pages::reports.'.$key);
            $page->company = $company;
            $page->budgetId = $budget->id;
            if ($key === 'budget-vs-actual') {
                $page->startDate = $start->toDateString();
                $page->endDate = $end->toDateString();
            }
            $outputs[$key] = $key === 'budget-overview' ? $page->table() : $page->report();
        }

        return ['lines' => $lines, 'outputs' => $outputs];
    }

    private static function salesTaxEvidence(Company $company, CarbonImmutable $start, CarbonImmutable $end): array
    {
        $payable = Account::query()->where('subtype', 'tax_payable')->orderBy('code')->firstOrFail();
        $agency = TaxAgency::create([
            'company_id' => $company->id, 'name' => 'Oracle GST', 'payable_account_id' => $payable->id,
        ]);
        $income = Account::query()->where('code', '4000')->sole();
        $bank = Account::query()->where('code', '1000')->sole();
        $expense = Account::query()->where('code', '6000')->sole();
        $post = function (string $number, ?string $source, Account $offset, int $amount, bool $posted) use ($company, $end, $payable): void {
            $entry = JournalEntry::create([
                'company_id' => $company->id, 'entry_no' => $number, 'entry_date' => $end->toDateString(),
                'source_type' => $source, 'is_posted' => $posted,
            ]);
            foreach ([[$payable, $amount], [$offset, -$amount]] as $i => [$account, $signed]) {
                $entry->lines()->create([
                    'account_id' => $account->id, 'line_order' => $i,
                    'debit_cents' => max(0, -$signed), 'credit_cents' => max(0, $signed),
                ]);
            }
        };
        $post('TAX-1', null, $income, 1203, true);
        $post('TAX-2', null, $expense, -401, true);
        $post('TAX-3', null, $bank, -202, true);
        $post('TAX-4', null, $income, 999, false);
        $calculator = app(ReportCalculator::class);
        $tax = $calculator->salesTaxForAgency($agency, $start, $end);
        $lines = $calculator->salesTaxLines($agency, $start, $end)->where('bucket', 'collected')->values();

        return [
            'summary' => ['agency' => $agency->name, 'payable_account' => $payable->code.' — '.$payable->name] + $tax,
            'drill' => $lines->map(fn (array $row) => [
                'entry_date' => $row['entry_date']->toDateString(), 'entry_no' => $row['entry_no'],
                'document' => $row['doc_label'], 'amount_cents' => $row['amount_cents'],
                'balance_effect_cents' => $row['balance_effect_cents'],
            ]),
        ];
    }

    private static function inventoryReportEvidence(Company $company, CarbonImmutable $date): array
    {
        $item = Item::factory()->create([
            'company_id' => $company->id, 'name' => 'Oracle Widget', 'sku' => 'WIDGET',
            'track_inventory' => true, 'qty_on_hand_cached' => 6, 'reorder_point' => 10,
            'unit_cost_cents_cached' => 267,
        ]);
        foreach ([[4, 250], [2, 300]] as [$quantity, $cost]) {
            $movement = StockMovement::create([
                'company_id' => $company->id, 'item_id' => $item->id, 'movement_date' => $date,
                'qty_change' => $quantity, 'unit_cost_cents' => $cost, 'total_cost_cents' => $quantity * $cost,
            ]);
            StockLayer::create([
                'company_id' => $company->id, 'item_id' => $item->id, 'stock_movement_id' => $movement->id,
                'qty_remaining' => $quantity, 'unit_cost_cents' => $cost,
            ]);
        }
        $report = app(InventoryReportBuilder::class);
        $withoutId = fn (array $row) => array_diff_key($row, ['item_id' => true]);
        $valuation = $report->valuationSummary($company);
        $valuation['rows'] = $valuation['rows']->map($withoutId);

        $movements = StockMovement::query()->where('item_id', $item->id)->orderBy('id')->get()->map(fn (StockMovement $movement) => [
            'movement_date' => $date->toDateString(),
            'qty_change' => (string) (int) $movement->qty_change,
            'unit_cost_cents' => (int) $movement->unit_cost_cents,
            'value_cents' => (int) $movement->total_cost_cents,
        ]);

        return ['stock' => $report->stockStatus($company)->map($withoutId), 'valuation' => $valuation, 'movements' => $movements];
    }

    private static function statementEvidence(array $report): array
    {
        foreach ($report as &$value) {
            if (is_array($value)) {
                $value = collect($value)->flatMap(fn (array $section) => $section['rows'])
                    ->map(fn (array $row) => array_diff_key($row, ['id' => true, 'section_id' => true]))
                    ->values()->all();
            }
        }
        unset($value);

        return $report;
    }

    /**
     * @return array<string, mixed>
     */
    private static function representativeLedger(): array
    {
        $scenario = app(ScenarioBuilder::class)->buildThreeYearScenario(perYear: 10);
        $company = $scenario->company;
        app()->instance('current_company', $company);

        $proof = app(ProofValidator::class)->validate($scenario);
        unset($proof['company']);

        return [
            'company' => self::companySummary($company),
            'generator' => 'App\\Services\\Proof\\ScenarioBuilder::buildThreeYearScenario',
            'generator_arguments' => ['perYear' => 10, 'years' => ScenarioBuilder::YEARS],
            'proof' => $proof,
            'accounts' => self::accounts($company),
            'contacts' => self::contacts($company, includeProfile: false),
            'journal' => self::journal($company),
            'documents' => self::documents($company),
            'applications' => self::applications($company),
            'inventory' => self::inventory($company),
            'assets' => self::assets($company),
            'trial_balance' => [
                '2023-12-31' => self::trialBalance($company, CarbonImmutable::create(2023, 12, 31)),
                '2024-12-31' => self::trialBalance($company, CarbonImmutable::create(2024, 12, 31)),
                '2025-12-31' => self::trialBalance($company, CarbonImmutable::create(2025, 12, 31)),
            ],
            'cash_basis' => [
                '2023' => self::cashBasis($company, CarbonImmutable::create(2023, 1, 1), CarbonImmutable::create(2023, 12, 31)),
                '2024' => self::cashBasis($company, CarbonImmutable::create(2024, 1, 1), CarbonImmutable::create(2024, 12, 31)),
                '2025' => self::cashBasis($company, CarbonImmutable::create(2025, 1, 1), CarbonImmutable::create(2025, 12, 31)),
            ],
            'aging' => self::aging($company, CarbonImmutable::create(2025, 12, 31)),
            'row_counts' => self::rowCounts($company),
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function largeQuickBooksImport(): array
    {
        $company = self::companyFor(self::LARGE_IMPORT, 'Oracle Large Import Co.');
        $conversionDate = CarbonImmutable::create(2025, 12, 31);
        $run = self::migrationRun($company, DataMigrationMode::FullHistory, $conversionDate, [
            'current_step' => 6,
            'auto_create_accounts' => true,
            'link_contact_names' => false,
            'reconstruct_documents' => false,
        ]);

        [$journalCsv, $chartCsv, $transactionCount] = self::buildLargeQuickBooksCsv();

        $directory = sys_get_temp_dir().'/lineledger-oracle-large-'.getmypid().'-'.bin2hex(random_bytes(4));
        if (! mkdir($directory, 0775, true) && ! is_dir($directory)) {
            throw new \RuntimeException("Cannot create large-oracle temp directory: {$directory}");
        }

        $journalPath = $directory.'/journal-large.csv';
        $chartPath = $directory.'/account-listing.csv';
        file_put_contents($journalPath, $journalCsv);
        file_put_contents($chartPath, $chartCsv);

        try {
            $ctx = self::context($company, $run, $conversionDate, [
                'sourceFormat' => 'csv',
                'autoCreateAccounts' => true,
                'linkContactNames' => false,
                'accountTypesPath' => $chartPath,
            ]);

            $result = app(GeneralLedgerReplayImporter::class)->commit([$journalPath], $ctx);
        } finally {
            @unlink($journalPath);
            @unlink($chartPath);
            @rmdir($directory);
        }

        return [
            'company' => self::companySummary($company),
            'migration_run' => self::migrationRunSummary($run->fresh()),
            'source_format' => 'csv',
            'generated_fixture' => [
                'generator' => 'ScenarioRunner::buildLargeQuickBooksCsv',
                'transactions' => $transactionCount,
                'journal_csv_bytes' => strlen($journalCsv),
                'journal_csv_sha256' => hash('sha256', $journalCsv),
                'account_listing_sha256' => hash('sha256', $chartCsv),
            ],
            'import' => self::importResult($result),
            'accounts' => self::accounts($company),
            'journal_totals' => self::journalTotals($company),
            'trial_balance' => self::trialBalance($company, $conversionDate),
            'cash_basis' => self::cashBasis($company, CarbonImmutable::create(2025, 1, 1), $conversionDate),
            'row_counts' => self::rowCounts($company),
        ];
    }

    /**
     * Deterministic QuickBooks Journal CSV + Account Listing for the large-import
     * smoke scenario. The amounts, dates and iteration order are formula-driven;
     * running the generator twice produces the same bytes.
     *
     * @return array{0: string, 1: string, 2: int}
     */
    private static function buildLargeQuickBooksCsv(): array
    {
        $accounts = [
            '9101 · Operating Bank' => 'Bank',
            '9102 · Trade Receivable Control' => 'Accounts Receivable',
            '9103 · Sales Tax Payable' => 'Other Current Liability',
            '9104 · Opening Equity' => 'Equity',
            '9105 · Service Revenue' => 'Income',
            '9106 · Subcontract Expense' => 'Expense',
            '9107 · Rent Expense' => 'Expense',
            '9108 · Payroll Expense' => 'Expense',
            '9109 · Software Expense' => 'Expense',
            '9110 · Travel Expense' => 'Expense',
        ];

        $chart = fopen('php://temp', 'r+');
        fputcsv($chart, ['Account', 'Type', 'Accnt. #']);
        foreach ($accounts as $label => $type) {
            $code = explode(' ', $label, 2)[0];
            fputcsv($chart, [$label, $type, $code]);
        }
        rewind($chart);
        $chartCsv = (string) stream_get_contents($chart);
        fclose($chart);

        $journal = fopen('php://temp', 'r+');
        fputcsv($journal, ['Trans #', 'Type', 'Date', 'Num', 'Name', 'Memo', 'Account', 'Debit', 'Credit']);

        $write = function (string $trans, string $type, string $date, string $num, string $name, array $lines) use ($journal): void {
            foreach (array_values($lines) as $index => [$account, $debit, $credit]) {
                fputcsv($journal, [
                    $index === 0 ? $trans : '',
                    $index === 0 ? $type : '',
                    $index === 0 ? $date : '',
                    $index === 0 ? $num : '',
                    $name,
                    '',
                    $account,
                    $debit === 0 ? '' : number_format($debit / 100, 2, '.', ''),
                    $credit === 0 ? '' : number_format($credit / 100, 2, '.', ''),
                ]);
            }
        };

        $write('L-000000', 'Deposit', '2023-01-02', '', 'Synthetic Opening', [
            ['9101 · Operating Bank', 10_000_000, 0],
            ['9104 · Opening Equity', 0, 10_000_000],
        ]);

        $transactionCount = 1;
        for ($i = 1; $i <= 2_000; $i++) {
            $year = 2023 + ($i % 3);
            $month = (($i - 1) % 12) + 1;
            $day = (($i - 1) % 27) + 2;
            $date = sprintf('%04d-%02d-%02d', $year, $month, $day);
            $base = 10_000 + (($i * 137) % 90_000);
            $transaction = $i % 5;

            // Invoices and their payments carry four times the routine expense
            // amount so the synthetic company stays solvent while volumes grow.
            $amount = $transaction <= 1 ? $base * 4 : $base;
            $trans = 'L-'.str_pad((string) $i, 6, '0', STR_PAD_LEFT);

            if ($transaction === 0) {
                $tax = intdiv($amount, 20);
                $write($trans, 'Invoice', $date, "INV-{$i}", 'Synthetic Customer', [
                    ['9102 · Trade Receivable Control', $amount, 0],
                    ['9105 · Service Revenue', 0, $amount - $tax],
                    ['9103 · Sales Tax Payable', 0, $tax],
                ]);
            } elseif ($transaction === 1) {
                $write($trans, 'Payment', $date, '', 'Synthetic Customer', [
                    ['9101 · Operating Bank', $amount, 0],
                    ['9102 · Trade Receivable Control', 0, $amount],
                ]);
            } elseif ($transaction === 2) {
                $expenseAccount = $i % 2 === 0 ? '9106 · Subcontract Expense' : '9107 · Rent Expense';
                $write($trans, 'Bill', $date, "BILL-{$i}", 'Synthetic Vendor', [
                    [$expenseAccount, $amount, 0],
                    ['9101 · Operating Bank', 0, $amount],
                ]);
            } elseif ($transaction === 3) {
                $write($trans, 'Cheque', $date, "CHQ-{$i}", 'Synthetic Payroll', [
                    ['9108 · Payroll Expense', $amount, 0],
                    ['9101 · Operating Bank', 0, $amount],
                ]);
            } else {
                $expenseAccount = $i % 2 === 0 ? '9109 · Software Expense' : '9110 · Travel Expense';
                $write($trans, 'Journal', $date, "JE-{$i}", 'Synthetic Operations', [
                    [$expenseAccount, $amount, 0],
                    ['9101 · Operating Bank', 0, $amount],
                ]);
            }

            $transactionCount++;
        }

        rewind($journal);
        $journalCsv = (string) stream_get_contents($journal);
        fclose($journal);

        return [$journalCsv, $chartCsv, $transactionCount];
    }

    /**
     * Backfill AR/AP control-line contacts from reconstructed documents, as the
     * production ReplayGeneralLedgerImport job does, and prove the second pass is
     * idempotent.
     *
     * @return array<string, mixed>
     */
    private static function backfillEvidence(Company $company): array
    {
        $before = self::controlLineContactState($company);
        $first = app(ContactLinkBackfiller::class)->backfill((int) $company->id);
        $after = self::controlLineContactState($company);
        $second = app(ContactLinkBackfiller::class)->backfill((int) $company->id);
        $afterSecond = self::controlLineContactState($company);

        return [
            'before' => $before,
            'first_pass' => $first,
            'after' => $after,
            'second_pass' => $second,
            'after_second_pass' => $afterSecond,
        ];
    }

    /**
     * Portable state of AR/AP control lines created by the replay: counts plus a
     * logical list of entry numbers, account codes and contacts (no database ids).
     *
     * @return array{ar: array<string, mixed>, ap: array<string, mixed>}
     */
    private static function controlLineContactState(Company $company): array
    {
        $contactMap = self::contactMap($company);
        $rows = DB::table('journal_lines as jl')
            ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
            ->join('accounts as a', 'a.id', '=', 'jl.account_id')
            ->where('je.company_id', $company->id)
            ->whereNotNull('je.source_external_id')
            ->whereIn('a.subtype', ['accounts_receivable', 'accounts_payable'])
            ->orderBy('je.entry_date')
            ->orderBy('je.entry_no')
            ->orderBy('jl.line_order')
            ->get(['je.entry_no', 'a.code', 'a.subtype', 'jl.debit_cents', 'jl.credit_cents', 'jl.contact_id']);

        $state = [
            'ar' => ['lines' => 0, 'tagged' => 0, 'untagged' => 0, 'detail' => []],
            'ap' => ['lines' => 0, 'tagged' => 0, 'untagged' => 0, 'detail' => []],
        ];

        foreach ($rows as $row) {
            $kind = $row->subtype === 'accounts_receivable' ? 'ar' : 'ap';
            $contact = $row->contact_id !== null ? ($contactMap[(int) $row->contact_id] ?? null) : null;

            $state[$kind]['lines']++;
            $state[$kind][$contact !== null ? 'tagged' : 'untagged']++;
            $state[$kind]['detail'][] = [
                'entry_no' => $row->entry_no,
                'account_code' => (string) $row->code,
                'debit_cents' => (int) $row->debit_cents,
                'credit_cents' => (int) $row->credit_cents,
                'contact' => $contact,
            ];
        }

        return $state;
    }

    /**
     * @return array{ar: int, ap: int}
     */
    private static function controlTotals(Company $company): array
    {
        $sum = function (string $subtype, string $expression) use ($company): int {
            $row = DB::table('journal_lines as jl')
                ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
                ->join('accounts as a', 'a.id', '=', 'jl.account_id')
                ->where('je.company_id', $company->id)
                ->where('je.is_posted', true)
                ->where('a.subtype', $subtype)
                ->selectRaw("COALESCE(SUM({$expression}), 0) AS balance_cents")
                ->first();

            return (int) ($row->balance_cents ?? 0);
        };

        return [
            'ar' => $sum('accounts_receivable', 'jl.debit_cents - jl.credit_cents'),
            'ap' => $sum('accounts_payable', 'jl.credit_cents - jl.debit_cents'),
        ];
    }

    /**
     * Cross-type logical document register. Document numbers, entry numbers and
     * all other identifiers are portable across SQLite and MySQL; no row ids are
     * recorded.
     *
     * @return list<array<string, mixed>>
     */
    private static function documentRegister(Company $company): array
    {
        $accountMap = self::accountMap($company);
        $contactMap = self::contactMap($company);
        $entries = DB::table('journal_entries')
            ->where('company_id', $company->id)
            ->get(['id', 'entry_no', 'source_type'])
            ->keyBy('id');

        $entryLink = function (mixed $entryId) use ($entries): array {
            $entry = $entryId !== null ? $entries->get((int) $entryId) : null;

            return [
                'journal_entry_no' => $entry->entry_no ?? null,
                'journal_source_type' => $entry !== null ? self::classBasename($entry->source_type) : null,
            ];
        };

        $register = [];

        $invoices = DB::table('invoices')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('invoice_date')
            ->orderBy('invoice_no')
            ->get();
        $invoiceLineCounts = DB::table('invoice_lines')
            ->whereIn('invoice_id', $invoices->pluck('id')->all() ?: [0])
            ->groupBy('invoice_id')
            ->selectRaw('invoice_id, COUNT(*) AS line_count')
            ->pluck('line_count', 'invoice_id');

        foreach ($invoices as $invoice) {
            $register[] = array_merge([
                'document_type' => 'invoice',
                'document_no' => $invoice->invoice_no,
                'contact' => $contactMap[(int) $invoice->contact_id] ?? null,
                'date' => self::dateString($invoice->invoice_date),
                'due_date' => self::dateString($invoice->due_date),
                'status' => $invoice->status,
                'total_cents' => (int) $invoice->total_cents,
                'amount_paid_cents' => (int) $invoice->amount_paid_cents,
                'is_opening_balance' => (bool) $invoice->is_opening_balance,
                'line_count' => (int) ($invoiceLineCounts[(int) $invoice->id] ?? 0),
            ], $entryLink($invoice->journal_entry_id));
        }

        $memos = DB::table('credit_memos')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('credit_memo_date')
            ->orderBy('credit_memo_no')
            ->get();
        $memoLines = DB::table('credit_memo_lines')
            ->whereIn('credit_memo_id', $memos->pluck('id')->all() ?: [0])
            ->orderBy('credit_memo_id')
            ->orderBy('line_order')
            ->get()
            ->groupBy('credit_memo_id');

        foreach ($memos as $memo) {
            $lines = [];
            foreach ($memoLines[(int) $memo->id] ?? [] as $line) {
                $lines[] = [
                    'account_code' => $accountMap[(int) $line->account_id]['code'] ?? null,
                    'description' => $line->description,
                    'quantity' => self::quantity($line->quantity),
                    'line_total_cents' => (int) $line->line_total_cents,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $register[] = array_merge([
                'document_type' => 'credit_memo',
                'document_no' => $memo->credit_memo_no,
                'contact' => $contactMap[(int) $memo->contact_id] ?? null,
                'date' => self::dateString($memo->credit_memo_date),
                'status' => $memo->status,
                'subtotal_cents' => (int) $memo->subtotal_cents,
                'tax_cents' => (int) $memo->tax_cents,
                'total_cents' => (int) $memo->total_cents,
                'lines' => $lines,
            ], $entryLink($memo->journal_entry_id));
        }

        $receipts = DB::table('customer_receipts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('receipt_date')
            ->orderBy('receipt_no')
            ->get();

        foreach ($receipts as $receipt) {
            $register[] = array_merge([
                'document_type' => 'customer_receipt',
                'document_no' => $receipt->receipt_no,
                'contact' => $contactMap[(int) $receipt->contact_id] ?? null,
                'date' => self::dateString($receipt->receipt_date),
                'status' => $receipt->status,
                'amount_cents' => (int) $receipt->amount_cents,
                'deposit_to_account' => $accountMap[(int) $receipt->deposit_to_account_id]['code'] ?? null,
            ], $entryLink($receipt->journal_entry_id));
        }

        $bills = DB::table('bills')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('bill_date')
            ->orderBy('bill_no')
            ->get();
        $billLineCounts = DB::table('bill_lines')
            ->whereIn('bill_id', $bills->pluck('id')->all() ?: [0])
            ->groupBy('bill_id')
            ->selectRaw('bill_id, COUNT(*) AS line_count')
            ->pluck('line_count', 'bill_id');

        foreach ($bills as $bill) {
            $register[] = array_merge([
                'document_type' => 'bill',
                'document_no' => $bill->bill_no,
                'contact' => $contactMap[(int) $bill->contact_id] ?? null,
                'vendor_reference' => $bill->vendor_reference,
                'date' => self::dateString($bill->bill_date),
                'due_date' => self::dateString($bill->due_date),
                'status' => $bill->status,
                'total_cents' => (int) $bill->total_cents,
                'amount_paid_cents' => (int) $bill->amount_paid_cents,
                'is_opening_balance' => (bool) $bill->is_opening_balance,
                'line_count' => (int) ($billLineCounts[(int) $bill->id] ?? 0),
            ], $entryLink($bill->journal_entry_id));
        }

        $payments = DB::table('bill_payments')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('payment_date')
            ->orderBy('payment_no')
            ->get();

        foreach ($payments as $payment) {
            $register[] = array_merge([
                'document_type' => 'bill_payment',
                'document_no' => $payment->payment_no,
                'contact' => $contactMap[(int) $payment->contact_id] ?? null,
                'date' => self::dateString($payment->payment_date),
                'status' => $payment->status,
                'amount_cents' => (int) $payment->amount_cents,
                'paid_from_account' => $accountMap[(int) $payment->paid_from_account_id]['code'] ?? null,
            ], $entryLink($payment->journal_entry_id));
        }

        $deposits = DB::table('deposits')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('deposit_date')
            ->orderBy('deposit_no')
            ->get();
        $depositLines = DB::table('deposit_lines')
            ->whereIn('deposit_id', $deposits->pluck('id')->all() ?: [0])
            ->orderBy('deposit_id')
            ->orderBy('line_order')
            ->get()
            ->groupBy('deposit_id');

        foreach ($deposits as $deposit) {
            $lines = [];
            foreach ($depositLines[(int) $deposit->id] ?? [] as $line) {
                $lines[] = [
                    'account_code' => $line->account_id !== null ? ($accountMap[(int) $line->account_id]['code'] ?? null) : null,
                    'contact' => $line->contact_id !== null ? ($contactMap[(int) $line->contact_id] ?? null) : null,
                    'description' => $line->description,
                    'amount_cents' => (int) $line->amount_cents,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $register[] = array_merge([
                'document_type' => 'deposit',
                'document_no' => $deposit->deposit_no,
                'date' => self::dateString($deposit->deposit_date),
                'status' => $deposit->status,
                'amount_cents' => (int) $deposit->amount_cents,
                'bank_account' => $accountMap[(int) $deposit->bank_account_id]['code'] ?? null,
                'lines' => $lines,
            ], $entryLink($deposit->journal_entry_id));
        }

        $cheques = DB::table('cheques')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('cheque_date')
            ->orderBy('cheque_no')
            ->get();
        $chequeLines = DB::table('cheque_lines')
            ->whereIn('cheque_id', $cheques->pluck('id')->all() ?: [0])
            ->orderBy('cheque_id')
            ->orderBy('line_order')
            ->get()
            ->groupBy('cheque_id');

        foreach ($cheques as $cheque) {
            $lines = [];
            foreach ($chequeLines[(int) $cheque->id] ?? [] as $line) {
                $lines[] = [
                    'account_code' => $accountMap[(int) $line->account_id]['code'] ?? null,
                    'description' => $line->description,
                    'amount_cents' => (int) $line->amount_cents,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $register[] = array_merge([
                'document_type' => 'cheque',
                'document_no' => $cheque->cheque_no,
                'payee_name' => $cheque->payee_name,
                'payee_contact' => $cheque->payee_contact_id !== null ? ($contactMap[(int) $cheque->payee_contact_id] ?? null) : null,
                'date' => self::dateString($cheque->cheque_date),
                'status' => $cheque->status,
                'amount_cents' => (int) $cheque->amount_cents,
                'bank_account' => $accountMap[(int) $cheque->bank_account_id]['code'] ?? null,
                'lines' => $lines,
            ], $entryLink($cheque->journal_entry_id));
        }

        $order = [
            'invoice' => 1,
            'credit_memo' => 2,
            'customer_receipt' => 3,
            'bill' => 4,
            'bill_payment' => 5,
            'deposit' => 6,
            'cheque' => 7,
        ];

        usort($register, fn (array $a, array $b): int => [$order[$a['document_type']], $a['date'], $a['document_no']] <=> [$order[$b['document_type']], $b['date'], $b['document_no']]);

        return $register;
    }

    /**
     * @return array<string, int>
     */
    private static function documentCounts(Company $company): array
    {
        $count = fn (string $table): int => (int) DB::table($table)
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->count();

        $counts = [
            'invoices' => $count('invoices'),
            'credit_memos' => $count('credit_memos'),
            'customer_receipts' => $count('customer_receipts'),
            'bills' => $count('bills'),
            'bill_payments' => $count('bill_payments'),
            'deposits' => $count('deposits'),
            'cheques' => $count('cheques'),
        ];

        $counts['total'] = array_sum($counts);

        return $counts;
    }

    /**
     * @return array<string, int>
     */
    private static function applicationCounts(Company $company): array
    {
        return [
            'receipt_applications' => (int) DB::table('receipt_applications as ra')
                ->join('customer_receipts as cr', 'cr.id', '=', 'ra.customer_receipt_id')
                ->where('cr.company_id', $company->id)
                ->count(),
            'bill_payment_applications' => (int) DB::table('bill_payment_applications as bpa')
                ->join('bill_payments as bp', 'bp.id', '=', 'bpa.bill_payment_id')
                ->where('bp.company_id', $company->id)
                ->count(),
        ];
    }

    /**
     * Transactions that stayed plain journal entries because their type is not a
     * reconstructable document or the transaction lacked a required contact.
     *
     * @return list<array<string, mixed>>
     */
    private static function plainJournalEntries(Company $company): array
    {
        $entries = DB::table('journal_entries')
            ->where('company_id', $company->id)
            ->where('source_type', 'qbd_import')
            ->whereNotNull('source_external_id')
            ->orderBy('entry_date')
            ->orderBy('entry_no')
            ->get(['id', 'entry_no', 'entry_date', 'memo']);

        $result = [];
        foreach ($entries as $entry) {
            $totals = DB::table('journal_lines')
                ->where('journal_entry_id', $entry->id)
                ->selectRaw('COUNT(*) AS line_count, COALESCE(SUM(debit_cents), 0) AS debit_cents, COALESCE(SUM(credit_cents), 0) AS credit_cents')
                ->first();

            $result[] = [
                'entry_no' => $entry->entry_no,
                'entry_date' => self::dateString($entry->entry_date),
                'memo' => $entry->memo,
                'line_count' => (int) $totals->line_count,
                'debit_cents' => (int) $totals->debit_cents,
                'credit_cents' => (int) $totals->credit_cents,
            ];
        }

        return $result;
    }

    /**
     * Prove the open-invoice/open-bill source transactions were kept out of the
     * replay, and that replay + open documents reconcile to the control accounts.
     *
     * @return array<string, mixed>
     */
    private static function openDocumentEvidence(Company $company, ImportResult $replayResult, ImportResult $openInvoiceResult, ImportResult $openBillResult): array
    {
        $register = self::documentRegister($company);
        $replayedNumbers = [];
        $openNumbers = [];

        foreach ($register as $document) {
            if (! in_array($document['document_type'], ['invoice', 'bill'], true)) {
                continue;
            }

            if ($document['is_opening_balance']) {
                $openNumbers[] = $document['document_no'];
            } else {
                $replayedNumbers[] = $document['document_no'];
            }
        }

        sort($replayedNumbers);
        sort($openNumbers);

        $overlap = array_values(array_intersect($replayedNumbers, $openNumbers));

        $memoReferences = [];
        foreach ($openNumbers as $number) {
            $referenced = DB::table('journal_entries')
                ->where('company_id', $company->id)
                ->whereNotNull('source_external_id')
                ->where('memo', 'like', '%'.$number.'%')
                ->exists();

            if ($referenced) {
                $memoReferences[] = $number;
            }
        }

        $openEntriesWithHash = array_merge(
            DB::table('invoices as d')
                ->join('journal_entries as je', 'je.id', '=', 'd.journal_entry_id')
                ->where('d.company_id', $company->id)
                ->where('d.is_opening_balance', true)
                ->whereNotNull('je.source_external_id')
                ->pluck('d.invoice_no')
                ->all(),
            DB::table('bills as d')
                ->join('journal_entries as je', 'je.id', '=', 'd.journal_entry_id')
                ->where('d.company_id', $company->id)
                ->where('d.is_opening_balance', true)
                ->whereNotNull('je.source_external_id')
                ->pluck('d.bill_no')
                ->all(),
        );

        $replayed = [
            'ar' => (int) ($replayResult->summary['ar_balance_cents'] ?? 0),
            'ap' => (int) ($replayResult->summary['ap_balance_cents'] ?? 0),
        ];
        $openTotals = [
            'ar' => (int) ($openInvoiceResult->summary['total_ar_cents'] ?? 0),
            'ap' => (int) ($openBillResult->summary['total_ap_cents'] ?? 0),
        ];
        $expected = [
            'ar' => $replayed['ar'] + $openTotals['ar'],
            'ap' => $replayed['ap'] + $openTotals['ap'],
        ];
        $posted = self::controlTotals($company);
        $differences = [
            'ar' => $posted['ar'] - $expected['ar'],
            'ap' => $posted['ap'] - $expected['ap'],
        ];

        return [
            'replayed_document_numbers' => $replayedNumbers,
            'open_document_numbers' => $openNumbers,
            'overlapping_document_numbers' => $overlap,
            'journal_memo_references_to_open_documents' => $memoReferences,
            'open_document_entries_with_source_external_id' => array_values($openEntriesWithHash),
            'replayed_control_cents' => $replayed,
            'open_document_totals_cents' => $openTotals,
            'expected_control_cents' => $expected,
            'posted_control_cents' => $posted,
            'difference_cents' => $differences,
            'created' => [
                'invoices' => (int) ($openInvoiceResult->summary['created'] ?? 0),
                'bills' => (int) ($openBillResult->summary['created'] ?? 0),
            ],
            'reconciled' => $overlap === []
                && $memoReferences === []
                && $openEntriesWithHash === []
                && $differences['ar'] === 0
                && $differences['ap'] === 0,
        ];
    }

    /**
     * @return array<string, int>
     */
    private static function reconstructionRowCounts(Company $company): array
    {
        $counts = self::rowCounts($company);
        $count = fn (string $table): int => (int) DB::table($table)->where('company_id', $company->id)->count();

        $counts['credit_memos'] = $count('credit_memos');
        $counts['deposits'] = $count('deposits');
        $counts['cheques'] = $count('cheques');
        $counts['receipt_applications'] = (int) DB::table('receipt_applications as ra')
            ->join('customer_receipts as cr', 'cr.id', '=', 'ra.customer_receipt_id')
            ->where('cr.company_id', $company->id)
            ->count();
        $counts['bill_payment_applications'] = (int) DB::table('bill_payment_applications as bpa')
            ->join('bill_payments as bp', 'bp.id', '=', 'bpa.bill_payment_id')
            ->where('bp.company_id', $company->id)
            ->count();

        return $counts;
    }

    /**
     * @return array<string, ?string>
     */
    private static function controlAccountSummary(Company $company): array
    {
        $summary = [];

        foreach (app(SystemAccountMapper::class)->currentMapping($company) as $role => $account) {
            $summary[$role] = $account?->code;
        }

        return $summary;
    }

    private static function classBasename(?string $value): ?string
    {
        if ($value === null) {
            return null;
        }

        $position = strrpos($value, '\\');

        return $position === false ? $value : substr($value, $position + 1);
    }

    /**
     * @return array<string, mixed>
     */
    private static function journalTotals(Company $company): array
    {
        $entries = DB::table('journal_entries')->where('company_id', $company->id)->count();

        $row = DB::table('journal_lines as jl')
            ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
            ->where('je.company_id', $company->id)
            ->where('jl.is_posted', true)
            ->selectRaw('COUNT(jl.id) AS line_count, COALESCE(SUM(jl.debit_cents), 0) AS debit_cents, COALESCE(SUM(jl.credit_cents), 0) AS credit_cents')
            ->first();

        $debit = (int) $row->debit_cents;
        $credit = (int) $row->credit_cents;

        return [
            'entries' => (int) $entries,
            'lines' => (int) $row->line_count,
            'debit_cents' => $debit,
            'credit_cents' => $credit,
            'balanced' => $debit === $credit,
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function companySummary(Company $company): array
    {
        return [
            'name' => $company->name,
            'currency_code' => $company->currency_code,
            'address_country' => $company->address_country,
            'fiscal_year_start_month' => (int) $company->fiscal_year_start_month,
            'locale' => $company->locale,
            'organization_type' => self::enumValue($company->organization_type),
            'lock_date' => self::dateString($company->lock_date),
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function migrationRunSummary(DataMigrationRun $run): array
    {
        return [
            'mode' => self::enumValue($run->modeEnum()),
            'status' => self::enumValue($run->status),
            'conversion_date' => self::dateString($run->conversion_date),
            'history_start_date' => self::dateString($run->history_start_date),
            'current_step' => (int) $run->current_step,
            'auto_create_accounts' => (bool) $run->auto_create_accounts,
            'link_contact_names' => (bool) $run->link_contact_names,
            'reconstruct_documents' => (bool) $run->reconstruct_documents,
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function importResult(ImportResult $result): array
    {
        $summary = $result->summary;
        ksort($summary);

        return [
            'ok' => $result->isOk(),
            'dry_run' => $result->isDryRun,
            'summary' => $summary,
            'errors' => $result->errors,
            'preview_rows' => count($result->previewRows),
            'created_records' => count($result->createdIds),
        ];
    }

    /**
     * @return list<array<string, mixed>>
     */
    private static function accounts(Company $company): array
    {
        $rows = DB::table('accounts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('code')
            ->orderBy('name')
            ->orderBy('id')
            ->get();

        $byId = [];
        foreach ($rows as $row) {
            $byId[(int) $row->id] = $row;
        }

        $totals = DB::table('journal_lines as jl')
            ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
            ->where('je.company_id', $company->id)
            ->where('jl.is_posted', true)
            ->groupBy('jl.account_id')
            ->selectRaw('jl.account_id, SUM(jl.debit_cents) AS debit_cents, SUM(jl.credit_cents) AS credit_cents')
            ->get()
            ->keyBy('account_id');

        $result = [];
        foreach ($rows as $row) {
            $total = $totals->get((int) $row->id);
            $debit = (int) ($total->debit_cents ?? 0);
            $credit = (int) ($total->credit_cents ?? 0);

            $result[] = [
                'code' => (string) $row->code,
                'name' => $row->name,
                'type' => $row->type,
                'subtype' => $row->subtype,
                'normal_balance' => $row->normal_balance,
                'parent_code' => $row->parent_id !== null ? ($byId[(int) $row->parent_id]->code ?? null) : null,
                'is_system' => (bool) $row->is_system,
                'is_active' => (bool) $row->is_active,
                'ledger_debit_cents' => $debit,
                'ledger_credit_cents' => $credit,
                'ledger_net_cents' => $debit - $credit,
                'stored_balance_cents' => (int) $row->balance_cents,
            ];
        }

        return $result;
    }

    /**
     * @return list<array<string, mixed>>
     */
    private static function contacts(Company $company, bool $includeProfile = true): array
    {
        $rows = DB::table('contacts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('display_name')
            ->orderBy('id')
            ->get();

        $result = [];
        foreach ($rows as $row) {
            $contact = [
                'display_name' => $row->display_name,
                'is_customer' => (bool) $row->is_customer,
                'is_vendor' => (bool) $row->is_vendor,
                'is_employee' => (bool) $row->is_employee,
                'is_active' => (bool) $row->is_active,
                'ar_balance_cents' => (int) $row->ar_balance_cents,
                'ap_balance_cents' => (int) $row->ap_balance_cents,
            ];

            if ($includeProfile) {
                $contact += [
                    'company_name' => $row->company_name,
                    'first_name' => $row->first_name,
                    'last_name' => $row->last_name,
                    'email' => $row->email,
                    'phone' => $row->phone,
                    'tax_number' => $row->tax_number,
                    'billing_line1' => $row->billing_line1,
                    'billing_line2' => $row->billing_line2,
                    'billing_city' => $row->billing_city,
                    'billing_region' => $row->billing_region,
                    'billing_postal_code' => $row->billing_postal_code,
                    'billing_country' => $row->billing_country,
                ];
            }

            $result[] = $contact;
        }

        return $result;
    }

    /**
     * @return array<string, mixed>
     */
    private static function journal(Company $company): array
    {
        $accountMap = self::accountMap($company);
        $contactMap = self::contactMap($company);

        $entries = DB::table('journal_entries')
            ->where('company_id', $company->id)
            ->orderBy('id')
            ->get();

        $linesByEntry = [];
        if ($entries->isNotEmpty()) {
            $lines = DB::table('journal_lines')
                ->whereIn('journal_entry_id', $entries->pluck('id')->all())
                ->orderBy('journal_entry_id')
                ->orderBy('line_order')
                ->orderBy('id')
                ->get();

            foreach ($lines as $line) {
                $linesByEntry[(int) $line->journal_entry_id][] = $line;
            }
        }

        $normalized = [];
        $totalDebit = 0;
        $totalCredit = 0;

        foreach ($entries as $entry) {
            $lines = [];
            foreach ($linesByEntry[(int) $entry->id] ?? [] as $line) {
                $account = $accountMap[(int) $line->account_id] ?? null;
                $debit = (int) $line->debit_cents;
                $credit = (int) $line->credit_cents;
                $totalDebit += $debit;
                $totalCredit += $credit;

                $lines[] = [
                    'account_code' => $account['code'] ?? null,
                    'account_name' => $account['name'] ?? null,
                    'debit_cents' => $debit,
                    'credit_cents' => $credit,
                    'memo' => $line->memo,
                    'contact' => $line->contact_id !== null ? ($contactMap[(int) $line->contact_id] ?? null) : null,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $normalized[] = [
                'entry_no' => $entry->entry_no,
                'entry_date' => self::dateString($entry->entry_date),
                'memo' => $entry->memo,
                'is_posted' => (bool) $entry->is_posted,
                'source_type' => $entry->source_type,
                'source_external_id_present' => $entry->source_external_id !== null,
                'source_external_id_length' => $entry->source_external_id !== null ? strlen((string) $entry->source_external_id) : null,
                'lines' => $lines,
            ];
        }

        usort($normalized, fn (array $a, array $b): int => [$a['entry_date'], $a['entry_no']] <=> [$b['entry_date'], $b['entry_no']]);

        return [
            'entries' => $normalized,
            'totals' => [
                'entries' => count($normalized),
                'lines' => array_sum(array_map(fn (array $entry): int => count($entry['lines']), $normalized)),
                'debit_cents' => $totalDebit,
                'credit_cents' => $totalCredit,
                'balanced' => $totalDebit === $totalCredit,
            ],
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function documents(Company $company): array
    {
        $accountMap = self::accountMap($company);
        $contactMap = self::contactMap($company);
        $paymentMethodMap = self::paymentMethodMap($company);

        $invoices = DB::table('invoices')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('invoice_date')
            ->orderBy('invoice_no')
            ->get();

        $invoiceLines = DB::table('invoice_lines')
            ->whereIn('invoice_id', $invoices->pluck('id')->all() ?: [0])
            ->orderBy('invoice_id')
            ->orderBy('line_order')
            ->get()
            ->groupBy('invoice_id');

        $normalizedInvoices = [];
        foreach ($invoices as $invoice) {
            $lines = [];
            foreach ($invoiceLines[(int) $invoice->id] ?? [] as $line) {
                $account = $accountMap[(int) $line->account_id] ?? null;
                $lines[] = [
                    'account_code' => $account['code'] ?? null,
                    'account_name' => $account['name'] ?? null,
                    'description' => $line->description,
                    'quantity' => self::quantity($line->quantity),
                    'unit_price_cents' => (int) $line->unit_price_cents,
                    'line_subtotal_cents' => (int) $line->line_subtotal_cents,
                    'line_tax_cents' => (int) $line->line_tax_cents,
                    'line_total_cents' => (int) $line->line_total_cents,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $normalizedInvoices[] = [
                'invoice_no' => $invoice->invoice_no,
                'contact' => $contactMap[(int) $invoice->contact_id] ?? null,
                'invoice_date' => self::dateString($invoice->invoice_date),
                'due_date' => self::dateString($invoice->due_date),
                'status' => $invoice->status,
                'subtotal_cents' => (int) $invoice->subtotal_cents,
                'tax_cents' => (int) $invoice->tax_cents,
                'total_cents' => (int) $invoice->total_cents,
                'amount_paid_cents' => (int) $invoice->amount_paid_cents,
                'is_opening_balance' => (bool) $invoice->is_opening_balance,
                'currency_code' => $invoice->currency_code ?? null,
                'fx_rate' => self::decimal($invoice->fx_rate, 8),
                'memo' => $invoice->memo,
                'lines' => $lines,
            ];
        }

        usort($normalizedInvoices, fn (array $a, array $b): int => [$a['invoice_date'], $a['invoice_no']] <=> [$b['invoice_date'], $b['invoice_no']]);

        $bills = DB::table('bills')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('bill_date')
            ->orderBy('bill_no')
            ->get();

        $billLines = DB::table('bill_lines')
            ->whereIn('bill_id', $bills->pluck('id')->all() ?: [0])
            ->orderBy('bill_id')
            ->orderBy('line_order')
            ->get()
            ->groupBy('bill_id');

        $normalizedBills = [];
        foreach ($bills as $bill) {
            $lines = [];
            foreach ($billLines[(int) $bill->id] ?? [] as $line) {
                $account = $accountMap[(int) $line->account_id] ?? null;
                $lines[] = [
                    'account_code' => $account['code'] ?? null,
                    'account_name' => $account['name'] ?? null,
                    'description' => $line->description,
                    'quantity' => self::quantity($line->quantity),
                    'unit_price_cents' => (int) $line->unit_price_cents,
                    'line_subtotal_cents' => (int) $line->line_subtotal_cents,
                    'line_tax_cents' => (int) $line->line_tax_cents,
                    'line_total_cents' => (int) $line->line_total_cents,
                    'line_order' => (int) $line->line_order,
                ];
            }

            $normalizedBills[] = [
                'bill_no' => $bill->bill_no,
                'contact' => $contactMap[(int) $bill->contact_id] ?? null,
                'vendor_reference' => $bill->vendor_reference,
                'bill_date' => self::dateString($bill->bill_date),
                'due_date' => self::dateString($bill->due_date),
                'status' => $bill->status,
                'subtotal_cents' => (int) $bill->subtotal_cents,
                'tax_cents' => (int) $bill->tax_cents,
                'total_cents' => (int) $bill->total_cents,
                'amount_paid_cents' => (int) $bill->amount_paid_cents,
                'is_opening_balance' => (bool) $bill->is_opening_balance,
                'currency_code' => $bill->currency_code ?? null,
                'fx_rate' => self::decimal($bill->fx_rate, 8),
                'memo' => $bill->memo,
                'lines' => $lines,
            ];
        }

        usort($normalizedBills, fn (array $a, array $b): int => [$a['bill_date'], $a['bill_no']] <=> [$b['bill_date'], $b['bill_no']]);

        $receipts = DB::table('customer_receipts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('receipt_date')
            ->orderBy('receipt_no')
            ->get();

        $normalizedReceipts = [];
        foreach ($receipts as $receipt) {
            $normalizedReceipts[] = [
                'receipt_no' => $receipt->receipt_no,
                'contact' => $contactMap[(int) $receipt->contact_id] ?? null,
                'receipt_date' => self::dateString($receipt->receipt_date),
                'deposit_to_account' => $accountMap[(int) $receipt->deposit_to_account_id]['code'] ?? null,
                'payment_method' => $receipt->payment_method_id !== null ? ($paymentMethodMap[(int) $receipt->payment_method_id] ?? null) : null,
                'reference' => $receipt->reference,
                'amount_cents' => (int) $receipt->amount_cents,
                'status' => $receipt->status,
                'memo' => $receipt->memo,
            ];
        }

        usort($normalizedReceipts, fn (array $a, array $b): int => [$a['receipt_date'], $a['receipt_no']] <=> [$b['receipt_date'], $b['receipt_no']]);

        $payments = DB::table('bill_payments')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('payment_date')
            ->orderBy('payment_no')
            ->get();

        $normalizedPayments = [];
        foreach ($payments as $payment) {
            $normalizedPayments[] = [
                'payment_no' => $payment->payment_no,
                'contact' => $contactMap[(int) $payment->contact_id] ?? null,
                'payment_date' => self::dateString($payment->payment_date),
                'paid_from_account' => $accountMap[(int) $payment->paid_from_account_id]['code'] ?? null,
                'payment_method' => $payment->payment_method_id !== null ? ($paymentMethodMap[(int) $payment->payment_method_id] ?? null) : null,
                'reference' => $payment->reference,
                'amount_cents' => (int) $payment->amount_cents,
                'status' => $payment->status,
                'memo' => $payment->memo,
            ];
        }

        usort($normalizedPayments, fn (array $a, array $b): int => [$a['payment_date'], $a['payment_no']] <=> [$b['payment_date'], $b['payment_no']]);

        return [
            'invoices' => $normalizedInvoices,
            'bills' => $normalizedBills,
            'customer_receipts' => $normalizedReceipts,
            'bill_payments' => $normalizedPayments,
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function applications(Company $company): array
    {
        $receiptApplications = DB::table('receipt_applications as ra')
            ->join('customer_receipts as cr', 'cr.id', '=', 'ra.customer_receipt_id')
            ->join('invoices as i', 'i.id', '=', 'ra.invoice_id')
            ->where('cr.company_id', $company->id)
            ->orderBy('cr.receipt_no')
            ->orderBy('i.invoice_no')
            ->get([
                'cr.receipt_no',
                'i.invoice_no',
                'ra.amount_cents',
            ]);

        $billApplications = DB::table('bill_payment_applications as bpa')
            ->join('bill_payments as bp', 'bp.id', '=', 'bpa.bill_payment_id')
            ->join('bills as b', 'b.id', '=', 'bpa.bill_id')
            ->where('bp.company_id', $company->id)
            ->orderBy('bp.payment_no')
            ->orderBy('b.bill_no')
            ->get([
                'bp.payment_no',
                'b.bill_no',
                'bpa.amount_cents',
            ]);

        return [
            'receipt_applications' => $receiptApplications->map(fn ($row): array => [
                'receipt_no' => $row->receipt_no,
                'invoice_no' => $row->invoice_no,
                'amount_cents' => (int) $row->amount_cents,
            ])->all(),
            'bill_payment_applications' => $billApplications->map(fn ($row): array => [
                'payment_no' => $row->payment_no,
                'bill_no' => $row->bill_no,
                'amount_cents' => (int) $row->amount_cents,
            ])->all(),
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function inventory(Company $company): array
    {
        $accountMap = self::accountMap($company);

        $items = DB::table('items')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('sku')
            ->orderBy('name')
            ->get();

        $normalizedItems = [];
        foreach ($items as $item) {
            $normalizedItems[] = [
                'sku' => $item->sku,
                'name' => $item->name,
                'track_inventory' => (bool) $item->track_inventory,
                'qty_on_hand' => self::quantity($item->qty_on_hand_cached),
                'unit_cost_cents' => (int) $item->unit_cost_cents_cached,
                'default_price_cents' => (int) $item->default_price_cents,
                'income_account' => $accountMap[(int) $item->income_account_id]['code'] ?? null,
                'inventory_asset_account' => $accountMap[(int) $item->inventory_asset_account_id]['code'] ?? null,
                'cogs_account' => $accountMap[(int) $item->cogs_account_id]['code'] ?? null,
            ];
        }

        $adjustments = DB::table('stock_adjustments')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('adjustment_date')
            ->orderBy('adjustment_no')
            ->get();

        $adjustmentLines = DB::table('stock_adjustment_lines as sal')
            ->join('stock_adjustments as sa', 'sa.id', '=', 'sal.stock_adjustment_id')
            ->join('items as i', 'i.id', '=', 'sal.item_id')
            ->where('sa.company_id', $company->id)
            ->orderBy('sa.adjustment_no')
            ->orderBy('sal.line_order')
            ->get(['sa.adjustment_no', 'i.sku', 'sal.qty_change', 'sal.unit_cost_cents', 'sal.line_order'])
            ->groupBy('adjustment_no');

        $normalizedAdjustments = [];
        foreach ($adjustments as $adjustment) {
            $normalizedAdjustments[] = [
                'adjustment_no' => $adjustment->adjustment_no,
                'adjustment_date' => self::dateString($adjustment->adjustment_date),
                'reason' => $adjustment->reason,
                'notes' => $adjustment->notes,
                'lines' => ($adjustmentLines[$adjustment->adjustment_no] ?? collect())->map(fn ($line): array => [
                    'sku' => $line->sku,
                    'qty_change' => self::quantity($line->qty_change),
                    'unit_cost_cents' => (int) $line->unit_cost_cents,
                    'line_order' => (int) $line->line_order,
                ])->all(),
            ];
        }

        usort($normalizedAdjustments, fn (array $a, array $b): int => [$a['adjustment_date'], $a['adjustment_no']] <=> [$b['adjustment_date'], $b['adjustment_no']]);

        $movements = DB::table('stock_movements as sm')
            ->join('items as i', 'i.id', '=', 'sm.item_id')
            ->where('sm.company_id', $company->id)
            ->orderBy('sm.movement_date')
            ->orderBy('sm.id')
            ->get(['i.sku', 'sm.movement_date', 'sm.qty_change', 'sm.unit_cost_cents', 'sm.total_cost_cents', 'sm.source_type', 'sm.notes']);

        $normalizedMovements = $movements->map(fn ($row): array => [
            'sku' => $row->sku,
            'movement_date' => self::dateString($row->movement_date),
            'qty_change' => self::quantity($row->qty_change),
            'unit_cost_cents' => (int) $row->unit_cost_cents,
            'total_cost_cents' => (int) $row->total_cost_cents,
            'source_type' => $row->source_type !== null ? class_basename($row->source_type) : null,
            'notes' => $row->notes,
        ])->all();

        usort($normalizedMovements, fn (array $a, array $b): int => [$a['movement_date'], $a['sku'], $a['qty_change']] <=> [$b['movement_date'], $b['sku'], $b['qty_change']]);

        $layers = DB::table('stock_layers as sl')
            ->join('items as i', 'i.id', '=', 'sl.item_id')
            ->where('sl.company_id', $company->id)
            ->orderBy('i.sku')
            ->orderBy('sl.id')
            ->get(['i.sku', 'sl.qty_remaining', 'sl.unit_cost_cents']);

        return [
            'items' => $normalizedItems,
            'stock_adjustments' => $normalizedAdjustments,
            'stock_movements' => $normalizedMovements,
            'stock_layers' => $layers->map(fn ($row): array => [
                'sku' => $row->sku,
                'qty_remaining' => self::quantity($row->qty_remaining),
                'unit_cost_cents' => (int) $row->unit_cost_cents,
            ])->all(),
        ];
    }

    /**
     * @return list<array<string, mixed>>
     */
    private static function assets(Company $company): array
    {
        $accountMap = self::accountMap($company);
        $categoryNames = DB::table('asset_categories')
            ->where('company_id', $company->id)
            ->pluck('name', 'id');

        $rows = DB::table('assets')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('asset_no')
            ->get();

        $result = [];
        foreach ($rows as $row) {
            $result[] = [
                'asset_no' => $row->asset_no,
                'name' => $row->name,
                'category' => $row->asset_category_id !== null ? ($categoryNames[(int) $row->asset_category_id] ?? null) : null,
                'asset_account' => $accountMap[(int) $row->asset_account_id]['code'] ?? null,
                'accumulated_depreciation_account' => $row->accumulated_depreciation_account_id !== null
                    ? ($accountMap[(int) $row->accumulated_depreciation_account_id]['code'] ?? null)
                    : null,
                'depreciation_expense_account' => $row->depreciation_expense_account_id !== null
                    ? ($accountMap[(int) $row->depreciation_expense_account_id]['code'] ?? null)
                    : null,
                'acquired_date' => self::dateString($row->acquired_date),
                'in_service_date' => self::dateString($row->in_service_date),
                'cost_cents' => (int) $row->cost_cents,
                'salvage_value_cents' => (int) $row->salvage_value_cents,
                'useful_life_months' => $row->useful_life_months !== null ? (int) $row->useful_life_months : null,
                'status' => $row->status,
                'serial_number' => $row->serial_number,
                'location' => $row->location,
                'description' => $row->description,
            ];
        }

        return $result;
    }

    /**
     * @return array<string, mixed>
     */
    private static function trialBalance(Company $company, CarbonImmutable $asOf): array
    {
        $rows = app(ReportCalculator::class)
            ->trialBalance($company, $asOf->endOfDay())
            ->map(function (array $row): array {
                $account = self::trialBalanceAccount($row['account']);

                return [
                    'account_code' => (string) $account->code,
                    'account_name' => $account->name,
                    'type' => self::enumValue($account->type),
                    'subtype' => self::enumValue($account->subtype),
                    'normal_balance' => self::enumValue($account->normal_balance),
                    'balance_cents' => (int) $row['balance'],
                ];
            })
            ->values()
            ->all();

        $raw = DB::table('journal_lines as jl')
            ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
            ->where('je.company_id', $company->id)
            ->where('jl.is_posted', true)
            ->whereDate('je.entry_date', '<=', $asOf->toDateString())
            ->selectRaw('COALESCE(SUM(jl.debit_cents), 0) AS debit_cents, COALESCE(SUM(jl.credit_cents), 0) AS credit_cents')
            ->first();

        $byType = [];
        foreach (AccountType::cases() as $type) {
            $byType[$type->value] = 0;
        }
        foreach ($rows as $row) {
            $byType[$row['type']] += $row['balance_cents'];
        }

        return [
            'as_of' => $asOf->toDateString(),
            'rows' => $rows,
            'totals' => [
                'raw_debit_cents' => (int) $raw->debit_cents,
                'raw_credit_cents' => (int) $raw->credit_cents,
                'balanced' => (int) $raw->debit_cents === (int) $raw->credit_cents,
                'by_type_cents' => $byType,
                'net_income_cents' => $byType[AccountType::Income->value] - $byType[AccountType::Expense->value],
            ],
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function cashBasis(Company $company, CarbonImmutable $start, CarbonImmutable $end): array
    {
        $accountMap = self::accountMap($company);
        $changes = app(CashBasisCalculator::class)->periodChangesByAccount($company, $start->startOfDay(), $end->endOfDay());

        $rows = [];
        $income = 0;
        $expense = 0;

        foreach ($changes as $accountId => $amount) {
            $account = $accountMap[(int) $accountId] ?? null;

            if ($account === null || $amount === 0) {
                continue;
            }

            if ($account['type'] === AccountType::Income->value) {
                $income += $amount;
            } elseif ($account['type'] === AccountType::Expense->value) {
                $expense += $amount;
            }

            $rows[] = [
                'account_code' => $account['code'],
                'account_name' => $account['name'],
                'type' => $account['type'],
                'amount_cents' => $amount,
            ];
        }

        usort($rows, fn (array $a, array $b): int => strcmp($a['account_code'], $b['account_code']));

        return [
            'period_start' => $start->toDateString(),
            'period_end' => $end->toDateString(),
            'rows' => $rows,
            'totals' => [
                'income_cents' => $income,
                'expense_cents' => $expense,
                'net_income_cents' => $income - $expense,
            ],
        ];
    }

    /**
     * @return array<string, mixed>
     */
    private static function aging(Company $company, CarbonImmutable $asOf): array
    {
        $builder = app(OpenDocumentAgingBuilder::class);

        $normalize = function (string $kind) use ($builder, $company, $asOf): array {
            $summary = $builder->summary($company, $kind, $asOf->endOfDay(), owingOnly: false);

            $rows = array_map(fn (array $row): array => [
                'name' => $row['name'],
                'current_cents' => $row['current'],
                'b1_30_cents' => $row['b1_30'],
                'b31_60_cents' => $row['b31_60'],
                'b61_90_cents' => $row['b61_90'],
                'b90_plus_cents' => $row['b90_plus'],
                'total_cents' => $row['total'],
            ], $summary['rows']);

            usort($rows, fn (array $a, array $b): int => strcmp($a['name'], $b['name']));

            return [
                'rows' => $rows,
                'totals' => $summary['totals'],
            ];
        };

        return [
            'as_of' => $asOf->toDateString(),
            'receivable' => $normalize('ar'),
            'payable' => $normalize('ap'),
        ];
    }

    /**
     * @return array<int, array{code: string, name: string, type: string}>
     */
    private static function accountMap(Company $company): array
    {
        $map = [];

        DB::table('accounts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('id')
            ->get(['id', 'code', 'name', 'type'])
            ->each(function ($row) use (&$map): void {
                $map[(int) $row->id] = [
                    'code' => (string) $row->code,
                    'name' => $row->name,
                    'type' => $row->type,
                ];
            });

        return $map;
    }

    /**
     * @return array<int, string>
     */
    private static function paymentMethodMap(Company $company): array
    {
        return DB::table('payment_methods')
            ->where('company_id', $company->id)
            ->pluck('name', 'id')
            ->all();
    }

    /**
     * @return array<int, string>
     */
    private static function contactMap(Company $company): array
    {
        $map = [];

        DB::table('contacts')
            ->where('company_id', $company->id)
            ->whereNull('deleted_at')
            ->orderBy('id')
            ->get(['id', 'display_name'])
            ->each(function ($row) use (&$map): void {
                $map[(int) $row->id] = $row->display_name;
            });

        return $map;
    }

    private static function trialBalanceAccount(mixed $value): Account
    {
        if (! $value instanceof Account) {
            throw new \RuntimeException('The trial balance did not return an Account model.');
        }

        return $value;
    }

    /**
     * Normalise a backed enum or its stored string value for snapshot evidence.
     */
    private static function enumValue(\BackedEnum|string|null $value): ?string
    {
        if ($value === null) {
            return null;
        }

        return $value instanceof \BackedEnum ? (string) $value->value : $value;
    }

    /**
     * Normalise a date column read through the query builder. Date columns come
     * back as date-only strings on MySQL and as "Y-m-d 00:00:00" on SQLite; the
     * golden evidence stores only the date so both drivers compare equal.
     */
    private static function dateString(mixed $value): ?string
    {
        if ($value === null || $value === '') {
            return null;
        }

        $text = (string) $value;

        return preg_match('/^\d{4}-\d{2}-\d{2}/', $text) === 1
            ? substr($text, 0, 10)
            : $text;
    }

    /**
     * Canonical four-decimal quantity. SQLite returns "1"/"25", MySQL returns
     * "1.0000"/"25.0000" for the same decimal column; the oracle stores one shape.
     */
    private static function quantity(mixed $value): string
    {
        return self::decimal($value, 4) ?? '0.0000';
    }

    /**
     * Canonical fixed-scale decimal text, or null when the source is null.
     */
    private static function decimal(mixed $value, int $scale): ?string
    {
        if ($value === null) {
            return null;
        }
        if (is_float($value)) {
            return number_format($value, $scale, '.', '');
        }

        $text = (string) $value;
        if (! preg_match('/^(-?)([0-9]+)(?:\.([0-9]+))?$/D', $text, $parts)) {
            throw new \UnexpectedValueException('Oracle expected fixed-point decimal text.');
        }

        $fraction = $parts[3] ?? '';
        $digits = $parts[2].str_pad(substr($fraction, 0, $scale), $scale, '0');
        if (isset($fraction[$scale]) && $fraction[$scale] >= '5') {
            $position = strlen($digits) - 1;
            for (; $position >= 0 && $digits[$position] === '9'; $position--) {
                $digits[$position] = '0';
            }
            if ($position < 0) {
                $digits = '1'.$digits;
            } else {
                $digits[$position] = chr(ord($digits[$position]) + 1);
            }
        }

        $digits = str_pad(ltrim($digits, '0'), $scale + 1, '0', STR_PAD_LEFT);
        $sign = trim($digits, '0') === '' ? '' : $parts[1];

        return $sign.($scale === 0 ? $digits : substr($digits, 0, -$scale).'.'.substr($digits, -$scale));
    }

    /**
     * @return array<string, int>
     */
    private static function rowCounts(Company $company): array
    {
        $count = fn (string $table): int => (int) DB::table($table)->where('company_id', $company->id)->count();

        $journalLineCount = (int) DB::table('journal_lines as jl')
            ->join('journal_entries as je', 'je.id', '=', 'jl.journal_entry_id')
            ->where('je.company_id', $company->id)
            ->count();

        $invoiceLineCount = (int) DB::table('invoice_lines as il')
            ->join('invoices as i', 'i.id', '=', 'il.invoice_id')
            ->where('i.company_id', $company->id)
            ->count();

        $billLineCount = (int) DB::table('bill_lines as bl')
            ->join('bills as b', 'b.id', '=', 'bl.bill_id')
            ->where('b.company_id', $company->id)
            ->count();

        return [
            'accounts' => $count('accounts'),
            'contacts' => $count('contacts'),
            'journal_entries' => $count('journal_entries'),
            'journal_lines' => $journalLineCount,
            'invoices' => $count('invoices'),
            'invoice_lines' => $invoiceLineCount,
            'bills' => $count('bills'),
            'bill_lines' => $billLineCount,
            'customer_receipts' => $count('customer_receipts'),
            'bill_payments' => $count('bill_payments'),
            'items' => $count('items'),
            'stock_adjustments' => $count('stock_adjustments'),
            'stock_movements' => $count('stock_movements'),
            'stock_layers' => $count('stock_layers'),
            'assets' => $count('assets'),
            'data_migration_runs' => $count('data_migration_runs'),
        ];
    }
}
