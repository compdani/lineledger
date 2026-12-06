<?php

use LineLedger\MigrationOracle\ScenarioRunner;
use LineLedger\MigrationOracle\Snapshot;

require_once dirname(__DIR__, 3).'/migration/oracles/src/Snapshot.php';
require_once dirname(__DIR__, 3).'/migration/oracles/src/ScenarioRunner.php';

/**
 * The committed golden snapshots are the migration-oracle baseline. Regenerate
 * them only with `php migration/oracles/bin/run.php --write` and review the
 * resulting financial evidence; never hand-edit a snapshot.
 */
function assertOracleSnapshot(string $key): void
{
    $root = dirname(__DIR__, 3);
    $actual = ScenarioRunner::run($key);
    $expected = Snapshot::load($root.'/migration/oracles/golden/'.$key.'.json');

    expect(Snapshot::diff($expected, $actual))
        ->toBe([], "The {$key} oracle differs from its committed golden snapshot.");
}

it('matches the QuickBooks Opening Balance golden snapshot', function () {
    assertOracleSnapshot('quickbooks-opening-balance');
});

it('matches the QuickBooks Full History Journal CSV golden snapshot', function () {
    assertOracleSnapshot('quickbooks-full-history-journal-csv');
});

it('matches the QuickBooks Full History native IIF golden snapshot', function () {
    assertOracleSnapshot('quickbooks-full-history-iif');
});

it('matches the QuickBooks Full History reconstruction golden snapshot', function () {
    assertOracleSnapshot('quickbooks-full-history-reconstruction');
});

it('matches the QuickBooks IIF reconstruction golden snapshot', function () {
    assertOracleSnapshot('quickbooks-full-history-iif-reconstruction');
});

it('captures the reconstruction lifecycle invariants', function (string $key) {
    $root = dirname(__DIR__, 3);
    $snapshot = Snapshot::load($root.'/migration/oracles/golden/'.$key.'.json');
    $evidence = $snapshot['evidence'];

    expect($evidence['preview']['before'])->toBe($evidence['preview']['after'])
        ->and($evidence['preview']['result']['created_records'])->toBe(0)
        ->and($evidence['idempotency']['unchanged'])->toBeTrue()
        ->and($evidence['idempotency']['journal_before'])->toBe($evidence['idempotency']['journal_after'])
        ->and($evidence['idempotency']['result']['summary']['committed'])->toBe(0)
        ->and($evidence['open_documents']['reconciled'])->toBeTrue()
        ->and($evidence['open_documents']['open_document_totals_cents'])->toBe(['ap' => 90000, 'ar' => 92000])
        ->and($evidence['open_documents']['overlapping_document_numbers'])->toBe([])
        ->and($evidence['open_documents']['journal_memo_references_to_open_documents'])->toBe([])
        ->and($evidence['open_documents']['open_document_entries_with_source_external_id'])->toBe([])
        ->and($evidence['replay']['result']['summary']['documents_created'])->toBe(19)
        ->and($evidence['replay']['control_totals_cents'])->toBe(['ap' => 40000, 'ar' => 225000])
        ->and($evidence['replay']['control_contacts']['first_pass']['updated'])->toBe(5)
        ->and($evidence['replay']['control_contacts']['second_pass']['updated'])->toBe(0)
        ->and($evidence['replay']['fallback_entries'])->toHaveCount(4)
        ->and($evidence['rollback']['removed_journal_entries'])->toBe(23)
        ->and($evidence['reimport']['restored']['journal_totals'])->toBeTrue()
        ->and($evidence['reimport']['restored']['document_counts'])->toBeTrue()
        ->and($evidence['reimport']['restored']['applications'])->toBeTrue()
        ->and($evidence['lock_choices']['default_full_history']['lock_date'])->toBeNull()
        ->and($evidence['lock_choices']['explicit_lock_at_history_start']['lock_date'])->toBe('2024-01-01');

    $documentTypes = array_values(array_unique(array_column($evidence['document_register'], 'document_type')));
    $order = ['invoice', 'credit_memo', 'customer_receipt', 'bill', 'bill_payment', 'deposit', 'cheque'];

    expect(array_values(array_intersect($order, $documentTypes)))->toBe($order);

    $journal = $evidence['journal']['totals'];
    expect($journal['balanced'])->toBeTrue()
        ->and($journal['debit_cents'])->toBe($journal['credit_cents']);

    $trial = $evidence['trial_balance']['totals'];
    expect($trial['balanced'])->toBeTrue()
        ->and($trial['raw_debit_cents'])->toBe($trial['raw_credit_cents']);

    $rollbackJournal = $evidence['rollback']['journal_totals'];
    expect($rollbackJournal['balanced'])->toBeTrue()
        ->and($evidence['rollback']['document_counts']['total'])
        ->toBe($evidence['open_documents']['created']['invoices'] + $evidence['open_documents']['created']['bills']);
})->with(['quickbooks-full-history-reconstruction', 'quickbooks-full-history-iif-reconstruction']);

it('matches the representative ledger golden snapshot', function () {
    assertOracleSnapshot('representative-ledger');
});

it('matches the large QuickBooks import golden snapshot', function () {
    assertOracleSnapshot('quickbooks-large-import');
});

it('keeps every committed oracle snapshot internally consistent', function () {
    $root = dirname(__DIR__, 3);

    foreach (ScenarioRunner::keys() as $key) {
        $snapshot = Snapshot::load($root.'/migration/oracles/golden/'.$key.'.json');
        $evidence = $snapshot['evidence'];

        expect($snapshot['oracle'])->toBe($key)
            ->and($snapshot['format_version'])->toBe(Snapshot::FORMAT_VERSION);

        foreach ($snapshot['fixtures'] as $fixture) {
            $path = $root.'/migration/oracles/fixtures/'.$fixture['path'];

            expect(hash_file('sha256', $path))->toBe($fixture['sha256'])
                ->and(filesize($path))->toBe($fixture['bytes']);
        }

        $journal = $evidence['journal']['totals'] ?? $evidence['journal_totals'];
        expect($journal['balanced'])->toBeTrue()
            ->and($journal['debit_cents'])->toBe($journal['credit_cents']);

        $trialBalances = isset($evidence['trial_balance']['as_of'])
            ? [$evidence['trial_balance']]
            : array_values($evidence['trial_balance']);

        foreach ($trialBalances as $trialBalance) {
            expect($trialBalance['totals']['balanced'])->toBeTrue()
                ->and($trialBalance['totals']['raw_debit_cents'])->toBe($trialBalance['totals']['raw_credit_cents']);
        }
    }
});
