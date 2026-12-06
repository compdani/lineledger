<?php

declare(strict_types=1);

namespace LineLedger\MigrationOracle;

/**
 * Pure helpers for the migration-oracle artifacts: canonical JSON, golden
 * comparison and fixture checksums. This class must stay free of Laravel
 * dependencies so the runner can compare stored snapshots without booting the
 * application.
 */
final class Snapshot
{
    public const FORMAT_VERSION = 1;

    /**
     * Canonicalise a value: associative arrays get their keys sorted, lists keep
     * their deterministic order, and scalars stay untouched. The result is safe
     * to compare after a JSON round trip.
     */
    public static function canonicalize(mixed $value): mixed
    {
        if (! is_array($value)) {
            return $value;
        }

        if (array_is_list($value)) {
            return array_map(self::canonicalize(...), $value);
        }

        ksort($value, SORT_STRING);

        foreach ($value as $key => $item) {
            $value[$key] = self::canonicalize($item);
        }

        return $value;
    }

    public static function encode(array $snapshot): string
    {
        $snapshot = self::canonicalize($snapshot);

        return json_encode(
            $snapshot,
            JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_THROW_ON_ERROR,
        )."\n";
    }

    public static function write(string $path, array $snapshot): void
    {
        if (! is_dir(dirname($path)) && ! mkdir(dirname($path), 0775, true) && ! is_dir(dirname($path))) {
            throw new \RuntimeException('Cannot create snapshot directory: '.dirname($path));
        }

        $encoded = self::encode($snapshot);
        $temporary = $path.'.tmp';

        if (file_put_contents($temporary, $encoded) === false) {
            throw new \RuntimeException("Cannot write snapshot: {$path}");
        }

        if (! rename($temporary, $path)) {
            @unlink($temporary);
            throw new \RuntimeException("Cannot replace snapshot: {$path}");
        }
    }

    /**
     * @return array<string, mixed>
     */
    public static function load(string $path): array
    {
        if (! is_file($path)) {
            throw new \RuntimeException("Golden snapshot not found: {$path}");
        }

        $decoded = json_decode((string) file_get_contents($path), true, flags: JSON_THROW_ON_ERROR);

        if (! is_array($decoded)) {
            throw new \RuntimeException("Golden snapshot is not a JSON object: {$path}");
        }

        return $decoded;
    }

    /**
     * Return a bounded, readable list of differences. Paths use JSON-ish dot
     * notation so a failing oracle points at the first divergent field.
     *
     * @return list<array{path: string, expected: mixed, actual: mixed}>
     */
    public static function diff(mixed $expected, mixed $actual, string $path = '$', int $limit = 200): array
    {
        $differences = [];
        self::collectDiff($expected, $actual, $path, $differences, $limit);

        return array_slice($differences, 0, $limit);
    }

    /**
     * @param  list<array{path: string, expected: mixed, actual: mixed}>  $differences
     */
    private static function collectDiff(mixed $expected, mixed $actual, string $path, array &$differences, int $limit): void
    {
        if (count($differences) >= $limit) {
            return;
        }

        if (is_array($expected) && is_array($actual)) {
            if (array_is_list($expected) && array_is_list($actual)) {
                $max = max(count($expected), count($actual));

                for ($i = 0; $i < $max; $i++) {
                    if (! array_key_exists($i, $expected)) {
                        $differences[] = ['path' => "{$path}[{$i}]", 'expected' => '<missing>', 'actual' => $actual[$i]];
                    } elseif (! array_key_exists($i, $actual)) {
                        $differences[] = ['path' => "{$path}[{$i}]", 'expected' => $expected[$i], 'actual' => '<missing>'];
                    } else {
                        self::collectDiff($expected[$i], $actual[$i], "{$path}[{$i}]", $differences, $limit);
                    }

                    if (count($differences) >= $limit) {
                        return;
                    }
                }

                return;
            }

            $keys = array_keys($expected + $actual);

            foreach ($keys as $key) {
                $childPath = $path.'.'.$key;

                if (! array_key_exists($key, $expected)) {
                    $differences[] = ['path' => $childPath, 'expected' => '<missing>', 'actual' => $actual[$key]];
                } elseif (! array_key_exists($key, $actual)) {
                    $differences[] = ['path' => $childPath, 'expected' => $expected[$key], 'actual' => '<missing>'];
                } else {
                    self::collectDiff($expected[$key], $actual[$key], $childPath, $differences, $limit);
                }

                if (count($differences) >= $limit) {
                    return;
                }
            }

            return;
        }

        if ($expected !== $actual) {
            $differences[] = ['path' => $path, 'expected' => $expected, 'actual' => $actual];
        }
    }

    /**
     * @param  list<string>  $relativePaths
     * @return list<array{path: string, bytes: int, sha256: string}>
     */
    public static function fixtureManifest(string $fixtureRoot, array $relativePaths): array
    {
        $root = rtrim($fixtureRoot, DIRECTORY_SEPARATOR);
        $manifest = [];

        foreach ($relativePaths as $relativePath) {
            $path = $root.DIRECTORY_SEPARATOR.$relativePath;

            if (! is_file($path)) {
                throw new \RuntimeException("Oracle fixture is missing: {$relativePath}");
            }

            $manifest[] = [
                'path' => $relativePath,
                'bytes' => filesize($path),
                'sha256' => hash_file('sha256', $path),
            ];
        }

        usort($manifest, fn (array $a, array $b): int => strcmp($a['path'], $b['path']));

        return $manifest;
    }

    /**
     * Fixed two-decimal money text for human-readable parts of a snapshot.
     */
    public static function money(int $cents): string
    {
        $sign = $cents < 0 ? '-' : '';
        $absolute = abs($cents);

        return $sign.intdiv($absolute, 100).'.'.str_pad((string) ($absolute % 100), 2, '0', STR_PAD_LEFT);
    }
}
