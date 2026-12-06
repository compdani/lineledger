#!/usr/bin/env python3
"""List implemented parity rows whose test link does not reach the server.

A row is reported when its ``tests.link`` is null, points into ``web/`` (a Vue
test cannot prove a server route), or points at a Go file that never mentions
the route, command, schedule, queued job or export the row describes.  The
check is deliberately textual and conservative: a Go test that does not even
name the surface cannot be exercising it over HTTP.

Usage:
    python3 migration/list_unproven_rows.py [--manifest migration/parity-manifest.yaml]
"""

from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

try:
    import yaml
except ImportError:  # pragma: no cover
    sys.exit("PyYAML is required: python3 -m pip install 'pyyaml==6.0.2'")


# Exact aliases for rows whose Go test names the ported symbol rather than the
# Laravel route/signature. These are deliberate, not fuzzy matches.
ALIASES = {
    "web.banking.reconcile": ["reconciliation"],
    "web.bill-payments.print-cheque": ["print", "cheque"],
    "web.employee-portal.login.consume": ["auth-with-otp", "otp"],
    "web.portal.login.consume": ["auth-with-otp", "otp"],
    "web.payroll.staff-calendar": ["time-off-requests", "time_off_requests"],
    "web.payroll-schedules.index": ["payroll/schedules"],
    "web.reports.ap-aging": ["aging"],
    "web.reports.ar-aging": ["aging"],
    "web.reports.open-bills": ["open-bills", "aging"],
    "web.reports.open-invoices": ["open-invoices", "aging"],
    "web.two-factor.reconfirm": ["two-factor/confirm"],
    "job.command.app.upgrade": ["upgrade"],
    "export.report-pdf": ["print/reports.", "application/pdf"],
    "export.management-package-pdf": ["/management/", "export/pdf"],
    "export.memorized-group-zip": ["export/zip"],
    "export.attachment-download": ["/download"],
}


def tokens_for(surface: str, row: dict) -> list[str]:
    """Return lowercase tokens a Go test must contain to plausibly call the row."""
    key = str(row.get("key", ""))
    if key in ALIASES:
        return ALIASES[key]
    if surface == "web":
        uri = str(row.get("uri", ""))
        parts = [part for part in uri.split("/") if part and not part.startswith("{")]
        route = str(row.get("route", ""))
        tokens = []
        if parts:
            tokens.append("/".join(parts[-2:]) if len(parts) > 1 else parts[-1])
            tokens.append(parts[-1])
        if route:
            tokens.append(route.split(".")[-1])
        # A row whose URI is only a parameter or root is proven by its route name.
        return [token.lower() for token in tokens if token]
    if surface == "api":
        uri = str(row.get("uri", ""))
        parts = [part for part in uri.split("/") if part and not part.startswith("{")]
        return [part.lower() for part in parts[-2:]]
    if surface in {"command", "schedule"}:
        signature = str(row.get("signature", "")).split()[0].lower()
        return [signature] + target_tokens(row)
    if surface == "queued-job":
        class_name = str(row.get("class", ""))
        return [class_name.split("\\")[-1].lower()] + target_tokens(row)
    if surface == "export":
        source = str(row.get("source", ""))
        name = str(row.get("key", "")).split(".")[-1]
        return [name.lower(), source.split("#")[-1].split("\\")[-1].lower()] + target_tokens(row)
    if surface == "redirect":
        return [str(row.get("from", "")).lower()]
    return [str(row.get("key", "")).split(".")[-1].lower()] + target_tokens(row)


def target_tokens(row: dict) -> list[str]:
    """Words from the Go target, so tests of the ported function count."""
    target = str(row.get("target", ""))
    raw = target.split("#")[-1].split("/")[-1]
    words = [word for word in re.split(r"[-_]", raw.lower()) if word]
    tokens = [raw.lower(), "".join(words)]
    tokens.extend(word for word in words if len(word) > 3)
    return tokens


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--manifest", default="migration/parity-manifest.yaml")
    parser.add_argument("--root", default=".")
    args = parser.parse_args()
    root = Path(args.root).resolve()
    manifest = yaml.safe_load((root / args.manifest).read_text())

    rows: list[tuple[str, dict, str]] = []
    for section, surface, sub in (
        ("web", "web", "entries"),
        ("api", "api", "entries"),
        ("jobs", "command", "commands"),
        ("jobs", "schedule", "schedules"),
        ("jobs", "queued-job", "queued_jobs"),
        ("exports", "export", "entries"),
        ("redirects", "redirect", "entries"),
    ):
        for row in manifest.get(section, {}).get(sub, []):
            if isinstance(row, dict):
                rows.append((surface, row, section))

    unproven: list[tuple[str, str, str]] = []
    for surface, row, _section in rows:
        if row.get("status") not in {"implemented", "verified"}:
            continue
        key = str(row.get("key"))
        tests = row.get("tests") or {}
        link = tests.get("link")
        if not link:
            unproven.append((key, "link is null", ""))
            continue
        if str(link).startswith("web/"):
            unproven.append((key, "link is under web/", link))
            continue
        path = root / str(link)
        if not path.exists():
            unproven.append((key, "linked file is missing", link))
            continue
        text = path.read_text(errors="replace").lower()
        # Static documentation rows are a single SPA route table; the route
        # integration test reads routes/docs.php, which is the server contract.
        if key.startswith("web.docs.") and "routes/docs.php" in text:
            continue
        tokens = tokens_for(surface, row)
        if tokens and not any(token in text for token in tokens):
            unproven.append((key, "linked Go file does not name " + repr(tokens), link))

    print(f"{len(unproven)} implemented/verified row(s) without a server proof:")
    for key, reason, link in unproven:
        print(f"  {key:45} {reason} ({link})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
