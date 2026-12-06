#!/usr/bin/env php
<?php

declare(strict_types=1);

// ReportCatalog::definitions uses Laravel's translator; this snapshot uses the
// source English messages and needs neither a database nor Composer.
function __(string $message): string
{
    return $message;
}

$root = dirname(__DIR__, 3).'/old';
require $root.'/app/Support/Reporting/ReportCatalog.php';

$definitions = (new ReflectionMethod(App\Support\Reporting\ReportCatalog::class, 'definitions'))->invoke(null);
// Exclude statutory reports retired from the US PocketBase catalog.
$retired = [
    'payroll.reports.pd7a', 'payroll.reports.revenu-quebec', 'payroll.reports.workers-comp',
    'payroll.reports.remittances', 'payroll.reports.t4', 'payroll.reports.t4a',
    'payroll.reports.rl1', 'payroll.reports.roe', 'payroll.reports.verification',
    'reports.vat-return', 'reports.statutory-accounts', 'reports.gifi',
    'reports.t5013', 'reports.t2125', 'reports.t3010',
];
$routes = file_get_contents($root.'/routes/web.php').file_get_contents($root.'/routes/settings.php');
foreach ($definitions as &$category) {
    $category['reports'] = array_values(array_filter(
        $category['reports'],
        static fn (array $report): bool => ! in_array($report['key'], $retired, true),
    ));
    foreach ($category['reports'] as &$report) {
        $route = preg_quote($report['route'], '~');
        if (preg_match_all("~Route::[a-zA-Z]+\\('([^']+)'(?:(?!Route::|;).)*?->name\\('{$route}'\\)~s", $routes, $matches) !== 1) {
            throw new RuntimeException("Expected one Laravel path for {$report['route']}");
        }
        $path = trim($matches[1][0], '/');
        $report['path'] = '/'.$path;
    }
    unset($report);
}
unset($category);

echo json_encode($definitions, JSON_THROW_ON_ERROR | JSON_PRETTY_PRINT | JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES), PHP_EOL;
