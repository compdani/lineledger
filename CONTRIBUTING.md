# Contributing to LineLedger

LineLedger is **source-available** and open source under the **GNU Affero General
Public License v3 (AGPL-3.0)**. We are **not actively soliciting external
contributions or issues** — you're welcome to read, learn from, and fork the
project under the terms of the license.

That said, if you do decide to send a fix our way, this guide and our
[Code of Conduct](CODE_OF_CONDUCT.md) explain what's required before you start.

<br>

## Licensing & the CLA — read this first

- The project is licensed under **AGPL-3.0**. Your contributions are released
  under the same license.
- **By opening a pull request, you agree to our [Contributor License Agreement](CLA.md).**
  This is required for every contribution — there is no separate form to sign;
  submitting a PR is your acceptance. A maintainer may not merge a PR until this
  is satisfied.

If you can't agree to the CLA, please don't submit a PR.

<br>

## Development setup

For the PocketBase migration branch, follow the [Go and Vue setup](cmd/lineledger/README.md#local-setup).
Run `go test ./...` and `go vet ./...` from the root, and `npm test` and
`npm run build` from `web/`. Changes to parity rows also need the manifest
and schema checks in the [release checklist](docs/pocketbase-parity-checklist.md).

The in-app help starts from the retained Blade copy with PocketBase-specific
overrides in [migration/build_docs.py](migration/build_docs.py). Update the
source or the relevant override, run `python3 migration/build_docs.py` and
commit the regenerated `web/src/docs/content.ts`. The Vue build copies the
screenshots referenced by that file. Legacy screenshots are identified in the
help while recapture work is pending.

### Laravel reference app

The retained Laravel app lives in [old/](old/README.md). It is the parity
reference and is not deployed. Its setup, tests and lint steps are in
[old/README.md](old/README.md).

<br>

## Making changes

1. **Create a branch** off `pocketbase-migration` for the Go app:

   ```shell
   git checkout -b your-branch-name
   ```

2. **Make your changes.** Keep them focused — one logical change per pull request
   is much easier to review than a large mixed one.

3. **Test locally.** From the repository root:

   ```shell
   go test ./...
   go vet ./...
   (cd web && npm test && npm run build)
   ```

   Please add or update tests for any behavior you change. Changes to parity
   rows also need `python3 migration/check_parity_manifest.py` and
   `python3 migration/check_schema_map.py`.

4. **Run the matching CI checks.** The `migration-parity` workflow runs Go race
   tests, Vue tests and build, govulncheck, and the parity checks. The Laravel
   workflows (`tests`, `linter`, `security`) run from `old/`; see
   [old/README.md](old/README.md) if you change the Laravel reference.

5. **Commit** with a clear, concise message:

   ```shell
   git commit -m "Add a short, descriptive summary of the change"
   ```

6. **Push** to your fork:

   ```shell
   git push origin your-branch-name
   ```

7. **Open a pull request** against the LineLedger repository. Describe what the
   change does and why. Opening the PR confirms you agree to the
   [CLA](CLA.md).

<br>

## Coding standards

- Go code is `gofmt`-clean and passes `go vet`. Vue code passes
  `npm run typecheck` in `web/`.
- New features and bug fixes should come with tests.
- Prefer small, reviewable PRs and clear commit messages.
- Don't include unrelated formatting churn — it makes review harder.

<br>

## Security

For anything you believe is a **security vulnerability**, please do **not** open
a public issue. Email **hello@lineledger.ca** and read [SECURITY.md](SECURITY.md),
which sets out the disclosure process and the safe-harbour terms.
