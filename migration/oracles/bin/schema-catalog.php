<?php

declare(strict_types=1);

use Illuminate\Contracts\Console\Kernel;
use Illuminate\Support\Facades\Artisan;
use Illuminate\Support\Facades\Schema;

$root = dirname(__DIR__, 3).'/old';
require $root.'/vendor/autoload.php';

$app = require $root.'/bootstrap/app.php';
$app->make(Kernel::class)->bootstrap();

$connection = 'migration_schema_catalog';
config([
    'database.default' => $connection,
    "database.connections.{$connection}" => [
        'driver' => 'sqlite',
        'database' => ':memory:',
        'foreign_key_constraints' => true,
    ],
]);

if (Artisan::call('migrate', ['--database' => $connection, '--force' => true]) !== 0) {
    fwrite(STDERR, Artisan::output());
    exit(1);
}

$schema = Schema::connection($connection);
$catalog = [];
foreach ($schema->getTables() as $table) {
    $catalog[$table['name']] = $schema->getColumns($table['name']);
}
echo json_encode($catalog, JSON_THROW_ON_ERROR), PHP_EOL;
