#!/usr/bin/env php
<?php

declare(strict_types=1);

/**
 * Focused payroll-date oracle.
 *
 * Runs the Laravel enum and pay-run form algorithms (App\Enums\PayFrequency and
 * the computePeriod() helper on pages::payroll.pay-runs.form) against fixed
 * synthetic dates and writes the JSON fixture consumed by
 * internal/ledger/payroll_time_test.go. This script needs Composer's vendor/
 * autoloader, but it does not boot Laravel or touch a database.
 *
 * Usage: php migration/oracles/bin/payroll-dates.php > migration/oracles/golden/payroll-time.json
 */

use App\Enums\PayFrequency;
use Carbon\CarbonImmutable;

require_once __DIR__.'/../../../old/vendor/autoload.php';

/** Mirrors the private computePeriod() method in the pay-run form. */
function nextOpenPeriod(PayFrequency $frequency, string $anchor, ?string $lastPeriodEnd, string $today, int $offset): array
{
    if ($lastPeriodEnd !== null) {
        $periodEnd = $frequency->nextPeriodEnd(CarbonImmutable::parse($lastPeriodEnd));
    } else {
        $periodEnd = CarbonImmutable::parse($anchor);
        $todayDate = CarbonImmutable::parse($today);

        for ($guard = 0; $periodEnd->lt($todayDate) && $guard < 600; $guard++) {
            $periodEnd = $frequency->nextPeriodEnd($periodEnd);
        }
    }

    return [
        'period_start' => $frequency->periodStartFor($periodEnd)->toDateString(),
        'period_end' => $periodEnd->toDateString(),
        'pay_date' => $periodEnd->addDays($offset)->toDateString(),
    ];
}

$nextPeriodEnd = [];
$periodStart = [];
foreach ([
    ['weekly', '2025-01-08'],
    ['weekly', '2024-12-28'],
    ['biweekly', '2025-01-10'],
    ['semi_monthly', '2025-01-15'],
    ['semi_monthly', '2025-01-31'],
    ['semi_monthly', '2025-02-15'],
    ['semi_monthly', '2025-02-28'],
    ['monthly', '2025-01-31'],
    ['monthly', '2024-02-29'],
    ['monthly', '2025-12-31'],
] as [$frequency, $date]) {
    $nextPeriodEnd[] = [
        'frequency' => $frequency,
        'period_end' => $date,
        'next_period_end' => PayFrequency::from($frequency)->nextPeriodEnd(CarbonImmutable::parse($date))->toDateString(),
    ];
}
foreach ([
    ['weekly', '2025-01-15'],
    ['biweekly', '2025-01-15'],
    ['semi_monthly', '2025-01-15'],
    ['semi_monthly', '2025-01-31'],
    ['monthly', '2025-02-28'],
] as [$frequency, $date]) {
    $periodStart[] = [
        'frequency' => $frequency,
        'period_end' => $date,
        'period_start' => PayFrequency::from($frequency)->periodStartFor(CarbonImmutable::parse($date))->toDateString(),
    ];
}

$openPeriods = [];
foreach ([
    ['weekly', '2025-01-08', null, '2025-06-04', 0],
    ['biweekly', '2025-01-01', null, '2025-01-01', 5],
    ['biweekly', '2025-01-01', '2025-06-14', '2025-06-15', 5],
    ['monthly', '2025-01-15', null, '2025-06-04', 5],
    ['semi_monthly', '2025-01-15', null, '2025-01-20', 0],
    ['monthly', '2025-01-31', null, '2025-02-01', 0],
] as [$frequency, $anchor, $last, $today, $offset]) {
    $openPeriods[] = array_merge([
        'frequency' => $frequency,
        'anchor_period_end_date' => $anchor,
        'last_run_period_end' => $last,
        'today' => $today,
        'default_pay_offset_days' => $offset,
    ], nextOpenPeriod(PayFrequency::from($frequency), $anchor, $last, $today, $offset));
}

fwrite(STDOUT, json_encode([
    'source' => 'App\Enums\PayFrequency and pages::payroll.pay-runs.form computePeriod()',
    'next_period_end' => $nextPeriodEnd,
    'period_start' => $periodStart,
    'next_open_period' => $openPeriods,
], JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES).PHP_EOL);
