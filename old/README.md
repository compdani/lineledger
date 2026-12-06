# Laravel reference app

This folder holds the original LineLedger Laravel app (PHP 8.5+, Livewire,
Tailwind). Juniper Tally replaces it with the Go, PocketBase and Vue app in the
repository root. It is kept as the **parity reference**: the migration checks
read its routes, models, jobs and MCP classes, and the oracle scripts boot it to
capture golden fixtures. It is not deployed.

Do not add features here. Change it only to keep the reference runnable or to
capture parity evidence.

## What uses this folder

| Consumer | Reads |
| --- | --- |
| [`migration/check_parity_manifest.py`](../migration/check_parity_manifest.py) | `routes/`, `app/Console/Commands`, `app/Jobs`, `app/Mcp`, `app/Models/Company.php`, `database/migrations` |
| [`migration/check_schema_map.py`](../migration/check_schema_map.py) | `app/Models` |
| [`migration/build_docs.py`](../migration/build_docs.py) | `resources/views/pages/docs` (generates `web/src/docs/content.ts`) |
| [`migration/oracles/bin/`](../migration/oracles/README.md) | the booted app (`vendor/`, `bootstrap/app.php`) |
| [`web/scripts/copy-docs.mjs`](../web/scripts/copy-docs.mjs) and the [PocketBase image](../deploy/pocketbase/Dockerfile) | `public/docs/screenshots` |
| [`internal/web/routes_integration_test.go`](../internal/web/routes_integration_test.go) | `routes/docs.php` |

The Go app's OpenAPI contract is [`api/openapi.yaml`](../api/openapi.yaml).
`resources/api/openapi.yaml` here is the Laravel copy.

The Laravel CI workflows (`tests`, `linter`, `security`, `docker`) run with
`old/` as their working directory. Upstream release history and procedures are
in [CHANGELOG.md](CHANGELOG.md), [UPGRADING.md](UPGRADING.md) and
[RELEASING.md](RELEASING.md). The upstream backlog is [TODOS.md](TODOS.md), and
the Laravel 1.2.0 user manual is in [docs/manuals](docs/manuals/README.md).

## Run it

Run every command below from this folder (`cd old`). Use a disposable database
when capturing parity fixtures.

**Docker-only (no host PHP / Node / MySQL / poppler):** `docker compose up --build`.
The app is at <http://localhost:8000>, Mailpit at <http://localhost:8025>.
Commands such as Pest become `docker compose exec app sh docker/pest.sh` (never
plain `./vendor/bin/pest` in the container: compose's environment would point it
at the dev database).

Host-native loop:

1. **Install dependencies:**

   ```shell
   composer install
   npm install
   ```

2. **Create the databases.** `.env.example` defaults to MySQL, and the test suite
   uses a **separate** database from the app. Create both before migrating:

   ```shell
   mysql -u root -e "CREATE DATABASE lineledger; CREATE DATABASE lineledger_test;"
   ```

3. **Set up your environment:**

   ```shell
   cp .env.example .env
   php artisan key:generate
   php artisan migrate
   ```

4. **Run the app:**

   ```shell
   composer run dev
   ```

   This starts the PHP server, the **queue worker**, the log tailer, and Vite
   together. Backups, restores, recurring-document generation, and all outgoing
   mail are queued jobs, so without a worker they accumulate in the `jobs`
   table. If you run things separately, start `php artisan queue:listen`
   alongside `php artisan serve` and `npm run dev`.

## Test and lint

```shell
./vendor/bin/pest
DB_CONNECTION=sqlite DB_DATABASE=':memory:' ./vendor/bin/pest   # what CI runs
composer run test                                                # Pint check + the full suite
vendor/bin/phpstan analyse --memory-limit=1G                     # static analysis
```

- Locally the suite runs against **MySQL** (`lineledger_test`, from
  `phpunit.xml`), but CI runs it against **SQLite `:memory:`**. The two diverge
  on date handling, so run both.
- **Pint** — `vendor/bin/pint --dirty` fixes formatting; CI runs it in `--test`
  mode. Never pass a `.blade.php` path to Pint: the Volt single-file components
  (`⚡*.blade.php`) are excluded by the preset, but an explicit path bypasses
  that exclusion and mangles the file.
- **PHPStan / Larastan** — level 5, baselined in `phpstan-baseline.neon`, so it
  fails only on **new** findings.
- **Dependency audit** — `composer audit --locked` and `npm audit` run on every
  PR.

The parity checks that need the running app are run from here, pointing the
checker at the repository root:

```shell
php artisan route:list --json > /tmp/lineledger-routes.json
python3 ../migration/check_parity_manifest.py --root .. --runtime-routes /tmp/lineledger-routes.json
php ../migration/oracles/bin/schema-catalog.php > /tmp/lineledger-schema.json
python3 ../migration/check_schema_map.py --catalog /tmp/lineledger-schema.json
```
