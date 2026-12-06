#!/usr/bin/env php
<?php

declare(strict_types=1);

/**
 * Migration-oracle runner.
 *
 * Usage:
 *   php migration/oracles/bin/run.php --list
 *   php migration/oracles/bin/run.php --driver=sqlite --verify
 *   php migration/oracles/bin/run.php --driver=mysql --verify
 *   php migration/oracles/bin/run.php --driver=sqlite --scenario=quickbooks-full-history-iif --write
 *
 * SQLite uses a temporary file. MySQL creates a fresh schema on a local
 * disposable server and drops only the schema created for this run.
 */

use Illuminate\Contracts\Console\Kernel;
use Illuminate\Foundation\Application;
use Illuminate\Support\Facades\Artisan;
use Illuminate\Support\Facades\DB;
use LineLedger\MigrationOracle\ScenarioRunner;
use LineLedger\MigrationOracle\Snapshot;

$root = dirname(__DIR__, 3).'/old';

require_once __DIR__.'/../src/Snapshot.php';
require_once __DIR__.'/../src/ScenarioRunner.php';

$arguments = array_values(array_map(
    fn (mixed $argument): string => (string) $argument,
    (array) ($_SERVER['argv'] ?? []),
));
$options = parseOptions($arguments);

if (isset($options['help'])) {
    fwrite(STDOUT, <<<'TEXT'
LineLedger migration-oracle runner

  --list                         List scenario keys.
  --scenario=KEY[,KEY...]        Run selected scenarios (default: all).
  --driver=sqlite|mysql          Database driver (default: sqlite).
  --verify                       Compare against migration/oracles/golden (default).
  --write                        Write/refresh migration/oracles/golden.
  --golden=DIR                   Override the golden directory.
  --metrics-out=FILE             Write the environment/metrics report to FILE.
  --keep-db                      Keep the disposable SQLite file.
  --db-host=HOST                 MySQL host (default 127.0.0.1).
  --db-port=PORT                 MySQL port (default 3306).
  --db-name=PREFIX               MySQL schema prefix (default lineledger_oracle_test).
  --db-user=USER                 MySQL user (default root).
  --db-password=PASSWORD         MySQL password (default empty).
  --help                         Show this help.

TEXT);

    exit(0);
}

if (isset($options['list'])) {
    foreach (ScenarioRunner::keys() as $key) {
        fwrite(STDOUT, $key.PHP_EOL);
    }

    exit(0);
}

$driver = (string) ($options['driver'] ?? 'sqlite');
if (! in_array($driver, ['sqlite', 'mysql'], true)) {
    fail('--driver must be sqlite or mysql.');
}

$write = isset($options['write']);

if (! is_file($root.'/vendor/autoload.php')) {
    fail('vendor/autoload.php is missing. Install the Laravel dependencies first (composer install).');
}

// Ordinary interrupts should execute shutdown handlers for disposable databases.
if (function_exists('pcntl_signal') && function_exists('pcntl_async_signals')) {
    pcntl_async_signals(true);
    pcntl_signal(SIGINT, static fn (int $signal) => exit(128 + $signal));
    pcntl_signal(SIGTERM, static fn (int $signal) => exit(128 + $signal));
}

$databasePath = null;
$runId = bin2hex(random_bytes(8));
$bootstrapPath = sys_get_temp_dir().'/lineledger-oracle-'.$runId;

if ($driver === 'sqlite') {
    $databasePath = tempnam(sys_get_temp_dir(), 'lineledger-oracle-');
    if ($databasePath === false) {
        fail('Cannot create the temporary SQLite database.');
    }
    if (! isset($options['keep-db'])) {
        register_shutdown_function(static function () use ($databasePath): void {
            foreach (['', '-wal', '-shm'] as $suffix) {
                @unlink($databasePath.$suffix);
            }
        });
    }
    $databaseName = $databasePath;
    setEnvironment('DB_CONNECTION', 'sqlite');
    setEnvironment('DB_DATABASE', $databasePath);
    setEnvironment('DB_URL', '');
} else {
    $host = (string) ($options['db-host'] ?? '127.0.0.1');
    $port = (string) ($options['db-port'] ?? '3306');
    $prefix = (string) ($options['db-name'] ?? 'lineledger_oracle_test');
    $user = (string) ($options['db-user'] ?? 'root');
    $password = (string) ($options['db-password'] ?? '');

    if ($host === 'localhost') {
        $host = '127.0.0.1';
    }
    if (! in_array($host, ['127.0.0.1', '::1'], true)) {
        fail('MySQL requires a loopback host.');
    }
    if (! ctype_digit($port) || (int) $port < 1 || (int) $port > 65535) {
        fail('MySQL port must be an integer from 1 to 65535.');
    }
    if (! preg_match('/^[A-Za-z0-9_]{1,40}$/D', $prefix)) {
        fail('MySQL schema prefix must be 1–40 letters, digits or underscores.');
    }
    $databaseName = $prefix.'_'.$runId;
    createMysqlDatabase($host, $port, $databaseName, $user, $password);

    setEnvironment('DB_CONNECTION', 'mysql');
    setEnvironment('DB_DATABASE', $databaseName);
    setEnvironment('DB_HOST', $host);
    setEnvironment('DB_PORT', $port);
    setEnvironment('DB_USERNAME', $user);
    setEnvironment('DB_PASSWORD', $password);
    setEnvironment('DB_SOCKET', '');
    setEnvironment('DB_URL', '');
}

setEnvironment('APP_ENV', 'testing');
setEnvironment('APP_CONFIG_CACHE', $bootstrapPath.'-config.php');
setEnvironment('APP_DEBUG', 'false');
setEnvironment('APP_URL', 'http://localhost');
setEnvironment('CACHE_STORE', 'array');
setEnvironment('QUEUE_CONNECTION', 'sync');
setEnvironment('SESSION_DRIVER', 'array');
setEnvironment('MAIL_MAILER', 'array');
setEnvironment('BROADCAST_CONNECTION', 'null');
setEnvironment('PULSE_ENABLED', 'false');
setEnvironment('TELESCOPE_ENABLED', 'false');
setEnvironment('NIGHTWATCH_ENABLED', 'false');
setEnvironment('BANK_IMPORT_AI_ENABLED', 'false');
setEnvironment('TURNSTILE_ENABLED', 'false');
setEnvironment('BCRYPT_ROUNDS', '4');

setEnvironment('APP_KEY', 'base64:'.base64_encode(str_repeat('o', 32)));

require_once $root.'/vendor/autoload.php';

$app = require $root.'/bootstrap/app.php';
$app->useEnvironmentPath(dirname($bootstrapPath))->loadEnvironmentFrom(basename($bootstrapPath).'.env');
$app->make(Kernel::class)->bootstrap();

if (DB::connection()->getDriverName() !== $driver || DB::connection()->getDatabaseName() !== $databaseName) {
    fail('Laravel did not select the disposable oracle database.');
}

/** @var Application $app */
$scenarioKeys = isset($options['scenario'])
    ? array_values(array_filter(explode(',', (string) $options['scenario'])))
    : ScenarioRunner::keys();

if ($scenarioKeys === []) {
    fail('No scenario selected.');
}

foreach ($scenarioKeys as $key) {
    if (! in_array($key, ScenarioRunner::keys(), true)) {
        fail("Unknown scenario [{$key}]. Use --list.");
    }
}

$goldenDir = (string) ($options['golden'] ?? dirname(__DIR__).'/golden');
$report = [
    'runner' => 'migration/oracles',
    'driver' => $driver,
    'php_version' => PHP_VERSION,
    'database' => $databaseName,
    'scenarios' => [],
];
$failures = 0;

foreach ($scenarioKeys as $key) {
    fwrite(STDOUT, "== {$key} ==\n");

    $started = microtime(true);
    $migrateExit = Artisan::call('migrate:fresh', ['--force' => true]);
    if ($migrateExit !== 0) {
        fail("migrate:fresh failed for {$key}:\n".Artisan::output());
    }

    $snapshot = ScenarioRunner::run($key);
    $elapsed = microtime(true) - $started;

    $goldenPath = $goldenDir.'/'.$key.'.json';
    $differences = [];

    if ($write) {
        Snapshot::write($goldenPath, $snapshot);
        fwrite(STDOUT, "wrote {$goldenPath}\n");
    } else {
        $expected = Snapshot::load($goldenPath);
        $differences = Snapshot::diff($expected, $snapshot);

        if ($differences === []) {
            fwrite(STDOUT, "match {$goldenPath}\n");
        } else {
            $failures++;
            fwrite(STDERR, 'MISMATCH '.$goldenPath.' ('.count($differences)." shown)\n");
            foreach (array_slice($differences, 0, 20) as $difference) {
                fwrite(STDERR, '  '.$difference['path'].' expected='.json_encode($difference['expected']).' actual='.json_encode($difference['actual'])."\n");
            }
        }
    }

    $evidence = $snapshot['evidence'] ?? [];
    $rowCounts = $evidence['row_counts'] ?? [];

    $report['scenarios'][] = [
        'key' => $key,
        'elapsed_seconds' => round($elapsed, 3),
        'peak_php_memory_bytes' => memory_get_peak_usage(true),
        'peak_rss_bytes' => peakRssBytes(),
        'db_size_bytes' => databaseSizeBytes($driver, $databasePath, $databaseName),
        'db_file_bytes' => $driver === 'sqlite' && $databasePath !== null && is_file($databasePath) ? filesize($databasePath) : null,
        'row_counts' => $rowCounts,
        'snapshot_bytes' => strlen(Snapshot::encode($snapshot)),
        'matched' => $write ? null : ($differences === []),
    ];
}

if (isset($options['metrics-out'])) {
    $path = (string) $options['metrics-out'];
    if (! is_dir(dirname($path)) && ! mkdir(dirname($path), 0775, true) && ! is_dir(dirname($path))) {
        fail('Cannot create metrics directory: '.dirname($path));
    }
    file_put_contents($path, json_encode($report, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)."\n");
    fwrite(STDOUT, "metrics {$path}\n");
}

fwrite(STDOUT, json_encode($report, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)."\n");

exit($failures === 0 ? 0 : 1);

/**
 * @param  list<string>  $argv
 * @return array<string, string|bool>
 */
function parseOptions(array $argv): array
{
    $options = [];

    foreach (array_slice($argv, 1) as $argument) {
        if (! str_starts_with($argument, '--')) {
            continue;
        }

        $argument = substr($argument, 2);
        $value = true;

        if (str_contains($argument, '=')) {
            [$argument, $value] = explode('=', $argument, 2);
        }

        $options[$argument] = $value;
    }

    return $options;
}

function setEnvironment(string $key, string $value): void
{
    putenv("{$key}={$value}");
    $_ENV[$key] = $value;
    $_SERVER[$key] = $value;
}

function createMysqlDatabase(string $host, string $port, string $name, string $user, string $password): void
{
    try {
        $pdo = new PDO("mysql:host={$host};port={$port};charset=utf8mb4", $user, $password, [
            PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION,
            PDO::ATTR_TIMEOUT => 5,
        ]);
        $pdo->exec("CREATE DATABASE `{$name}` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci");
    } catch (Throwable $e) {
        fail("Cannot create the disposable MySQL database: {$e->getMessage()}");
    }

    register_shutdown_function(static function () use ($pdo, $name): void {
        try {
            $pdo->exec("DROP DATABASE `{$name}`");
        } catch (PDOException $e) {
            fwrite(STDERR, "Failed to remove oracle database {$name}: {$e->getMessage()}\n");
        }
    });
}

function databaseSizeBytes(string $driver, ?string $databasePath, string $databaseName): ?int
{
    if ($driver === 'sqlite') {
        return $databasePath !== null && is_file($databasePath) ? (int) filesize($databasePath) : null;
    }

    try {
        $row = DB::table('information_schema.tables')
            ->where('table_schema', $databaseName)
            ->selectRaw('COALESCE(SUM(data_length + index_length), 0) AS size_bytes')
            ->first();

        return (int) ($row->size_bytes ?? 0);
    } catch (Throwable) {
        return null;
    }
}

function peakRssBytes(): ?int
{
    $usage = getrusage();

    if (! is_array($usage) || ! isset($usage['ru_maxrss'])) {
        return null;
    }

    $value = (int) $usage['ru_maxrss'];

    // macOS reports bytes; Linux (and most other Unixes) report KiB.
    return PHP_OS_FAMILY === 'Darwin' ? $value : $value * 1024;
}

function fail(string $message): never
{
    fwrite(STDERR, $message.PHP_EOL);
    exit(2);
}
