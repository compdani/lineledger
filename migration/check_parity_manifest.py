#!/usr/bin/env python3
"""Validate the LineLedger PocketBase parity manifest.

Phase 0 (default) proves the scope freeze is structurally complete: every
first-party route/API operation/MCP capability/feature/job/export has one
stable key, a disposition, a target or replacement, a planned test id and a
fixture. It deliberately does *not* require future Go test files to exist.

When a row is marked implemented or verified, or when --release is used, proof
is required: the linked test file must exist, tests must be passing, verified
rows must carry evidence, and release mode requires every release-blocking row
to be verified (or explicitly approved as retired).

The checker also compares the manifest against the live route, API, MCP,
command, schedule and queue source so a new unassigned entry fails CI.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from collections import Counter
from pathlib import Path
from typing import Any, Iterable

try:
    import yaml
except ImportError:  # pragma: no cover - CI installs the pinned wheel
    sys.exit(
        "PyYAML is required. Install it with: python3 -m pip install 'pyyaml==6.0.2'"
    )

STATUSES = {"planned", "in_progress", "implemented", "verified", "retired", "blocked"}
DISPOSITIONS = {"port", "retain", "redirect", "replace", "retire"}
TEST_STATUSES = {"planned", "passing", "failing", "blocked", "not_applicable"}
HTTP_METHODS = {"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
FIXTURE_STATUSES = {"planned", "available", "verified", "retired"}
EXPORT_FORMATS = {"pdf", "xlsx", "csv", "docx", "gifi", "xml", "zip", "http"}
KEY_RE = re.compile(r"^[a-z0-9][a-z0-9._-]*$")

REQUIRED_TOP = (
    "manifest_version",
    "baseline",
    "purpose",
    "key_conventions",
    "status_definitions",
    "disposition_definitions",
    "proof_policy",
    "coverage",
    "fixtures",
    "web",
    "api",
    "mcp",
    "features",
    "jobs",
    "exports",
    "redirects",
    "package_routes",
)


class Report:
    def __init__(self) -> None:
        self.errors: list[str] = []
        self.warnings: list[str] = []

    def error(self, context: str, message: str) -> None:
        self.errors.append(f"{context}: {message}")

    def warn(self, context: str, message: str) -> None:
        self.warnings.append(f"{context}: {message}")


def deep_merge(base: dict[str, Any], override: dict[str, Any]) -> dict[str, Any]:
    result = dict(base)
    for key, value in override.items():
        if isinstance(value, dict) and isinstance(result.get(key), dict):
            result[key] = deep_merge(result[key], value)
        else:
            result[key] = value
    return result


def as_list(value: Any) -> list[Any]:
    if value is None:
        return []
    return value if isinstance(value, list) else [value]


def non_empty(value: Any) -> bool:
    if isinstance(value, str):
        return value.strip() != ""
    if isinstance(value, (list, dict)):
        return len(value) > 0
    return value is not None


def path_exists(root: Path, value: Any) -> bool:
    if not isinstance(value, str) or not value.strip():
        return False
    path = Path(value)
    if path.is_absolute() or ".." in path.parts:
        return False
    return (root / path).exists()


def fixture_refs(entry: dict[str, Any]) -> list[str]:
    tests = entry.get("tests")
    raw = tests.get("fixtures", entry.get("fixtures")) if isinstance(tests, dict) else entry.get("fixtures")
    return [str(item) for item in as_list(raw)]


def planned_tests(entry: dict[str, Any]) -> list[Any]:
    tests = entry.get("tests")
    return as_list(tests.get("planned")) if isinstance(tests, dict) else []


def check_entry(
    context: str,
    entry: dict[str, Any],
    surface: str,
    defaults: dict[str, Any],
    fixture_ids: set[str],
    root: Path,
    report: Report,
) -> None:
    if not isinstance(entry, dict):
        report.error(context, "entry must be a mapping")
        return
    effective = deep_merge(defaults, entry)
    key = effective.get("key")
    if not isinstance(key, str) or not KEY_RE.match(key):
        report.error(context, f"invalid or missing key: {key!r}")
        return
    ctx = f"{context}[{key}]"

    status = effective.get("status")
    if status not in STATUSES:
        report.error(ctx, f"invalid status {status!r}")
    disposition = effective.get("disposition")
    if disposition not in DISPOSITIONS:
        report.error(ctx, f"invalid disposition {disposition!r}")
    if not isinstance(effective.get("release_blocking"), bool):
        report.error(ctx, "release_blocking must be a boolean")

    target = effective.get("target")
    if isinstance(target, str) and target.startswith(("go:", "web:")):
        scheme, location = target.split(":", 1)
        path = location.split("#", 1)[0]
        base = root / "web" if scheme == "web" else root
        if not path_exists(base, path):
            report.error(ctx, f"target path does not exist: {target}")
    replacement = effective.get("replacement")
    if disposition == "retire":
        if not non_empty(replacement):
            report.error(ctx, "retire requires a replacement or retirement reason")
    elif disposition == "redirect":
        if not non_empty(target) or not non_empty(replacement):
            report.error(ctx, "redirect requires target and replacement")
    elif disposition == "replace":
        if not non_empty(replacement):
            report.error(ctx, "replace requires a replacement")
    else:
        if not non_empty(target):
            report.error(ctx, f"{disposition or 'active'} disposal requires a target")

    tests = effective.get("tests")
    if not isinstance(tests, dict):
        report.error(ctx, "tests must be a mapping")
        tests = {}
    planned = planned_tests(effective)
    if not planned:
        report.error(ctx, "tests.planned must contain at least one test id")
    if any(not isinstance(item, str) or not item.strip() for item in planned):
        report.error(ctx, "tests.planned entries must be non-empty strings")
    if any(isinstance(item, str) and item.strip() and not item.startswith("parity.") for item in planned):
        report.error(ctx, "tests.planned ids must use the parity. prefix")
    test_status = tests.get("status")
    if test_status not in TEST_STATUSES:
        report.error(ctx, f"invalid tests.status {test_status!r}")
    link = tests.get("link")
    if link is not None and not isinstance(link, str):
        report.error(ctx, "tests.link must be null or a repository-relative path")

    refs = fixture_refs(effective)
    if not refs and surface != "package":
        report.error(ctx, "at least one fixture reference is required")
    for ref in refs:
        if ref not in fixture_ids:
            report.error(ctx, f"unregistered fixture reference {ref!r}")

    if status in {"implemented", "verified"}:
        if not non_empty(link):
            report.error(ctx, "implemented/verified row requires tests.link")
        elif not path_exists(root, link):
            report.error(ctx, f"tests.link does not exist: {link}")
        elif str(link).startswith("web/") or str(link).endswith((".test.ts", ".test.js", ".spec.ts")):
            report.error(ctx, f"implemented/verified row must link a server test, not only a frontend test: {link}")
        if test_status != "passing":
            report.error(ctx, "implemented/verified row requires tests.status=passing")
    if status == "verified":
        evidence = as_list(tests.get("evidence"))
        if not evidence:
            report.error(ctx, "verified row requires tests.evidence")
        for item in evidence:
            if not path_exists(root, item):
                report.error(ctx, f"tests.evidence does not exist: {item}")
    if status == "blocked" and not non_empty(effective.get("blocker")):
        report.error(ctx, "blocked row requires a blocker")
    if status == "retired" and surface != "package":
        approval = effective.get("approval")
        if not isinstance(approval, dict) or not all(approval.get(k) for k in ("owner", "date", "reason")):
            report.error(ctx, "retired first-party row requires approval{owner,date,reason}")

    if surface == "web":
        for field in ("route", "methods", "uri", "handler", "audience"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required web field {field}")
        methods = as_list(effective.get("methods"))
        if not methods or any(method not in HTTP_METHODS for method in methods):
            report.error(ctx, f"invalid web methods {methods!r}")
        uri = effective.get("uri")
        if not isinstance(uri, str) or not uri.startswith("/"):
            report.error(ctx, "web uri must be an absolute application path")
    elif surface == "api":
        for field in ("route", "methods", "uri", "handler", "audience", "scope"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required api field {field}")
        methods = as_list(effective.get("methods"))
        if not methods or any(method not in HTTP_METHODS for method in methods):
            report.error(ctx, f"invalid api methods {methods!r}")
        uri = effective.get("uri")
        if not isinstance(uri, str) or not uri.startswith("/api/v1/"):
            report.error(ctx, "api uri must start with /api/v1/")
    elif surface == "mcp-server":
        for field in ("name", "source"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required MCP server field {field}")
    elif surface == "mcp-transport":
        for field in ("server", "uri", "methods", "auth"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required MCP transport field {field}")
        uri = effective.get("uri")
        if not isinstance(uri, str) or not uri.startswith("/mcp/"):
            report.error(ctx, "MCP transport uri must start with /mcp/")
    elif surface == "mcp-tool":
        for field in ("name", "server", "mode", "source", "ability"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required MCP tool field {field}")
        if effective.get("mode") not in {"read", "propose", "confirm"}:
            report.error(ctx, f"invalid MCP tool mode {effective.get('mode')!r}")
    elif surface == "mcp-resource":
        for field in ("name", "server", "uri", "source"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required MCP resource field {field}")
        uri = effective.get("uri")
        if not isinstance(uri, str) or not uri.startswith("lineledger://"):
            report.error(ctx, "MCP resource uri must start with lineledger://")
    elif surface == "mcp-prompt":
        for field in ("name", "server", "source"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required MCP prompt field {field}")
    elif surface == "feature":
        for field in ("name", "work_item", "acceptance", "target"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required feature field {field}")
    elif surface == "command":
        for field in ("signature", "source"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required command field {field}")
    elif surface == "schedule":
        for field in ("signature", "command_key", "cadence"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required schedule field {field}")
    elif surface == "queued-job":
        for field in ("class", "behavior", "source"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required queued job field {field}")
    elif surface == "export":
        if effective.get("format") not in EXPORT_FORMATS:
            report.error(ctx, f"invalid export format {effective.get('format')!r}")
        if not non_empty(effective.get("source")):
            report.error(ctx, "export requires a source")
    elif surface == "redirect":
        for field in ("from", "to", "methods", "status_code"):
            if not non_empty(effective.get(field)):
                report.error(ctx, f"missing required redirect field {field}")
        for field in ("from", "to"):
            value = effective.get(field)
            if not isinstance(value, str) or not value.startswith("/"):
                report.error(ctx, f"redirect {field} must start with /")
        if effective.get("status_code") not in {301, 302, 307, 308}:
            report.error(ctx, "redirect status_code must be 301, 302, 307 or 308")
        methods = as_list(effective.get("methods"))
        if not methods or any(method not in {"GET", "HEAD"} for method in methods):
            report.error(ctx, "redirect methods must be GET and/or HEAD")
    elif surface == "package":
        if not isinstance(effective.get("count"), int) or effective["count"] <= 0:
            report.error(ctx, "package count must be a positive integer")
        if not non_empty(effective.get("paths")):
            report.error(ctx, "package paths must be non-empty")
        if not non_empty(effective.get("reason")):
            report.error(ctx, "package reason must be non-empty")


def collect_entries(manifest: dict[str, Any]) -> Iterable[tuple[str, dict[str, Any], str, dict[str, Any]]]:
    top_defaults = manifest.get("defaults", {})
    for name, surface, sub in (
        ("web", "web", "entries"),
        ("api", "api", "entries"),
        ("mcp", "mcp-server", "servers"),
        ("mcp", "mcp-transport", "transports"),
        ("mcp", "mcp-tool", "tools"),
        ("mcp", "mcp-resource", "resources"),
        ("mcp", "mcp-prompt", "prompts"),
        ("features", "feature", "entries"),
        ("jobs", "command", "commands"),
        ("jobs", "schedule", "schedules"),
        ("jobs", "queued-job", "queued_jobs"),
        ("exports", "export", "entries"),
        ("redirects", "redirect", "entries"),
        ("package_routes", "package", "entries"),
    ):
        section = manifest.get(name, {})
        defaults = deep_merge(top_defaults, section.get("defaults", {}))
        for index, entry in enumerate(section.get(sub, [])):
            yield f"{name}.{sub}[{index}]", entry, surface, defaults


def validate_structure(
    manifest: dict[str, Any], root: Path, release: bool, report: Report
) -> tuple[dict[str, Any], list[tuple[str, dict[str, Any], str, dict[str, Any]]]]:
    for key in REQUIRED_TOP:
        if key not in manifest:
            report.error("manifest", f"missing required top-level key {key!r}")
    if not isinstance(manifest.get("manifest_version"), int):
        report.error("manifest", "manifest_version must be an integer")
    baseline = manifest.get("baseline", {})
    if not isinstance(baseline, dict):
        report.error("manifest.baseline", "must be a mapping")
    else:
        commit = baseline.get("commit", "")
        if not isinstance(commit, str) or not re.match(r"^[0-9a-f]{40}$", commit):
            report.error("manifest.baseline", "commit must be a 40-character lowercase SHA")
        if not non_empty(baseline.get("version")):
            report.error("manifest.baseline", "version is required")

    fixtures = manifest.get("fixtures", [])
    fixture_ids: set[str] = set()
    fixture_by_id: dict[str, dict[str, Any]] = {}
    if not isinstance(fixtures, list):
        report.error("fixtures", "must be a list")
        fixtures = []
    for index, fixture in enumerate(fixtures):
        ctx = f"fixtures[{index}]"
        if not isinstance(fixture, dict):
            report.error(ctx, "must be a mapping")
            continue
        fixture_id = fixture.get("id")
        if not isinstance(fixture_id, str) or not fixture_id.startswith("fixtures."):
            report.error(ctx, f"invalid fixture id {fixture_id!r}")
            continue
        if fixture_id in fixture_ids:
            report.error(ctx, f"duplicate fixture id {fixture_id!r}")
            continue
        fixture_ids.add(fixture_id)
        fixture_by_id[fixture_id] = fixture
        if fixture.get("status") not in FIXTURE_STATUSES:
            report.error(ctx, f"invalid fixture status {fixture.get('status')!r}")
        if not non_empty(fixture.get("work_item")):
            report.error(ctx, "fixture work_item is required")
        if not non_empty(fixture.get("description")):
            report.error(ctx, "fixture description is required")

    entries = list(collect_entries(manifest))
    seen_keys: dict[str, str] = {}
    seen_tests: dict[str, str] = {}
    route_names: dict[str, str] = {}
    api_routes: dict[str, str] = {}
    mcp_names: dict[str, str] = {}
    command_signatures: dict[str, str] = {}
    schedule_signatures: dict[str, str] = {}
    queued_job_classes: dict[str, str] = {}
    redirects_from: dict[str, str] = {}

    for context, entry, surface, defaults in entries:
        check_entry(context, entry, surface, defaults, fixture_ids, root, report)
        if not isinstance(entry, dict):
            continue
        effective = deep_merge(defaults, entry)
        key = effective.get("key")
        if isinstance(key, str):
            if key in seen_keys:
                report.error(context, f"duplicate key {key!r} also used by {seen_keys[key]}")
            else:
                seen_keys[key] = context
        for test_id in planned_tests(effective):
            if not isinstance(test_id, str) or not test_id.strip():
                continue
            if test_id in seen_tests:
                report.error(context, f"duplicate planned test id {test_id!r} also used by {seen_tests[test_id]}")
            else:
                seen_tests[test_id] = context
        if surface == "web":
            route = effective.get("route")
            if isinstance(route, str):
                if route in route_names:
                    report.error(context, f"duplicate web route name {route!r} also used by {route_names[route]}")
                else:
                    route_names[route] = context
        if surface == "api":
            route = effective.get("route")
            if isinstance(route, str) and effective.get("kind") != "public-spec":
                if route in api_routes:
                    report.error(context, f"duplicate API route name {route!r} also used by {api_routes[route]}")
                else:
                    api_routes[route] = context
        if surface.startswith("mcp-"):
            name = effective.get("name") or effective.get("uri")
            if isinstance(name, str) and surface in {"mcp-tool", "mcp-resource", "mcp-prompt"}:
                if name in mcp_names:
                    report.error(context, f"duplicate MCP name/uri {name!r} also used by {mcp_names[name]}")
                else:
                    mcp_names[name] = context
        if surface == "command":
            signature = effective.get("signature")
            if isinstance(signature, str):
                if signature in command_signatures:
                    report.error(
                        context,
                        f"duplicate command signature {signature!r} also used by {command_signatures[signature]}",
                    )
                else:
                    command_signatures[signature] = context
        if surface == "schedule":
            signature = effective.get("signature")
            if isinstance(signature, str):
                if signature in schedule_signatures:
                    report.error(
                        context,
                        f"duplicate schedule signature {signature!r} also used by {schedule_signatures[signature]}",
                    )
                else:
                    schedule_signatures[signature] = context
        if surface == "queued-job":
            class_name = effective.get("class")
            if isinstance(class_name, str):
                if class_name in queued_job_classes:
                    report.error(
                        context,
                        f"duplicate queued job class {class_name!r} also used by {queued_job_classes[class_name]}",
                    )
                else:
                    queued_job_classes[class_name] = context
        if surface == "redirect":
            source = effective.get("from")
            if isinstance(source, str):
                if source in redirects_from:
                    report.error(context, f"duplicate redirect source {source!r} also used by {redirects_from[source]}")
                else:
                    redirects_from[source] = context

    # Cross-reference features, web route keys, export sources and MCP servers.
    web_keys = {
        deep_merge(deep_merge(manifest.get("defaults", {}), manifest.get("web", {}).get("defaults", {})), entry).get("key")
        for entry in manifest.get("web", {}).get("entries", [])
        if isinstance(entry, dict)
    }
    feature_keys = {
        deep_merge(deep_merge(manifest.get("defaults", {}), manifest.get("features", {}).get("defaults", {})), entry).get("key")
        for entry in manifest.get("features", {}).get("entries", [])
        if isinstance(entry, dict)
    }
    server_keys = {
        deep_merge(deep_merge(manifest.get("defaults", {}), manifest.get("mcp", {}).get("defaults", {})), entry).get("key")
        for entry in manifest.get("mcp", {}).get("servers", [])
        if isinstance(entry, dict)
    }
    for context, entry, surface, defaults in entries:
        if not isinstance(entry, dict):
            continue
        effective = deep_merge(defaults, entry)
        key = effective.get("key")
        feature = effective.get("feature")
        if feature and feature not in feature_keys:
            report.error(f"{context}[{key}]", f"unknown feature reference {feature!r}")
        if surface in {"mcp-transport", "mcp-tool", "mcp-resource", "mcp-prompt"}:
            server = effective.get("server")
            if server not in server_keys:
                report.error(f"{context}[{key}]", f"unknown MCP server reference {server!r}")
        if surface == "export":
            for source_route in as_list(effective.get("source_routes")):
                if source_route not in web_keys:
                    report.error(f"{context}[{key}]", f"source route {source_route!r} is not a web row")
        replacement = effective.get("replacement")
        if isinstance(replacement, str) and replacement.startswith("web.") and replacement not in web_keys:
            report.error(f"{context}[{key}]", f"replacement web row {replacement!r} does not exist")
        if surface == "mcp-server":
            for property_name, declared_field in (
                ("tools", "tools"),
                ("resources", "resources"),
                ("prompts", "prompts"),
            ):
                actual_count = sum(
                    1
                    for candidate in manifest.get("mcp", {}).get(property_name, [])
                    if isinstance(candidate, dict) and candidate.get("server") == key
                )
                if isinstance(effective.get(declared_field), int) and effective[declared_field] != actual_count:
                    report.error(
                        f"{context}[{key}]",
                        f"declared {declared_field}={effective[declared_field]} but {actual_count} rows are assigned",
                    )

    # Validate schedule -> command references.
    command_entries = [
        deep_merge(deep_merge(manifest.get("defaults", {}), manifest.get("jobs", {}).get("defaults", {})), entry)
        for entry in manifest.get("jobs", {}).get("commands", [])
    ]
    command_keys = {entry.get("key") for entry in command_entries}
    for entry in manifest.get("jobs", {}).get("schedules", []):
        effective = deep_merge(
            deep_merge(manifest.get("defaults", {}), manifest.get("jobs", {}).get("defaults", {})),
            entry,
        )
        command_key = effective.get("command_key")
        if command_key not in command_keys:
            report.error(f"jobs.schedules[{effective.get('key')}]", f"unknown command_key {command_key!r}")
        else:
            matching = next(item for item in command_entries if item.get("key") == command_key)
            if matching.get("signature") != effective.get("signature"):
                report.error(
                    f"jobs.schedules[{effective.get('key')}]",
                    f"signature {effective.get('signature')!r} does not match {command_key}",
                )

    # Coverage arithmetic.
    web_count = len(manifest.get("web", {}).get("entries", []))
    api_entries = manifest.get("api", {}).get("entries", [])
    api_public = sum(1 for entry in api_entries if isinstance(entry, dict) and entry.get("kind") == "public-spec")
    api_operations = len(api_entries) - api_public
    mcp = manifest.get("mcp", {})
    mcp_tools = mcp.get("tools", [])
    actual = {
        "web_routes": web_count,
        "api_operations": api_operations,
        "api_public_documents": api_public,
        "mcp_servers": len(mcp.get("servers", [])),
        "mcp_transports": len(mcp.get("transports", [])),
        "mcp_read_tools": sum(1 for item in mcp_tools if item.get("mode") == "read"),
        "mcp_write_tools": sum(1 for item in mcp_tools if item.get("mode") in {"propose", "confirm"}),
        "mcp_resources": len(mcp.get("resources", [])),
        "mcp_prompts": len(mcp.get("prompts", [])),
        "features": len(manifest.get("features", {}).get("entries", [])),
        "commands": len(manifest.get("jobs", {}).get("commands", [])),
        "scheduled_tasks": len(manifest.get("jobs", {}).get("schedules", [])),
        "queued_jobs": len(manifest.get("jobs", {}).get("queued_jobs", [])),
        "exports": len(manifest.get("exports", {}).get("entries", [])),
        "redirects": len(manifest.get("redirects", {}).get("entries", [])),
        "package_registrations": sum(
            item.get("count", 0)
            for item in manifest.get("package_routes", {}).get("entries", [])
            if isinstance(item, dict)
        ),
    }
    expected = manifest.get("coverage", {}).get("expected", {})
    for key, value in expected.items():
        if key not in actual:
            report.error("coverage", f"unknown expected counter {key!r}")
        elif actual[key] != value:
            report.error("coverage", f"{key}: manifest has {actual[key]}, expected {value}")

    status_counts = Counter()
    release_blockers = 0
    referenced_fixtures: set[str] = set()
    for context, entry, surface, defaults in entries:
        if not isinstance(entry, dict):
            continue
        effective = deep_merge(defaults, entry)
        status = effective.get("status")
        if status in STATUSES:
            status_counts[status] += 1
        if effective.get("release_blocking") is True:
            release_blockers += 1
            referenced_fixtures.update(fixture_refs(effective))
            if release:
                if status == "retired":
                    approval = effective.get("approval")
                    if not isinstance(approval, dict) or not all(approval.get(k) for k in ("owner", "date", "reason")):
                        report.error(
                            f"{context}[{effective.get('key')}]",
                            "release mode allows retired only with approval{owner,date,reason}",
                        )
                elif status != "verified":
                    report.error(
                        f"{context}[{effective.get('key')}]",
                        f"release-blocking row must be verified, found {status!r}",
                    )
    if release:
        for fixture_id in sorted(referenced_fixtures):
            fixture = fixture_by_id.get(fixture_id)
            if fixture and fixture.get("status") not in {"available", "verified"}:
                report.error(
                    f"fixtures[{fixture_id}]",
                    f"release-blocking rows reference a {fixture.get('status')!r} fixture",
                )

    summary = {
        "actual": actual,
        "expected": expected,
        "statuses": dict(sorted(status_counts.items())),
        "release_blockers": release_blockers,
        "unique_keys": len(seen_keys),
        "unique_tests": len(seen_tests),
        "fixtures": len(fixture_ids),
    }
    return summary, entries


# Laravel sources moved under old/ when the Go app became the main tree.
LARAVEL_DIR = "old"


def source_audit(manifest: dict[str, Any], root: Path, report: Report) -> dict[str, int]:
    counts: dict[str, int] = {}

    # Web names, including Laravel's named route groups (currently edit-locks.).
    manifest_routes = {
        entry.get("route")
        for entry in manifest.get("web", {}).get("entries", [])
        if isinstance(entry, dict)
    }
    prefixes: set[str] = set()
    literals: list[tuple[str, str]] = []
    for filename in ("routes/web.php", "routes/settings.php", "routes/admin.php", "routes/docs.php"):
        path = root / LARAVEL_DIR / filename
        if not path.exists():
            report.error("source", f"missing route file {filename}")
            continue
        text = path.read_text()
        for match in re.finditer(r"->name\(\s*'([^']+)'", text):
            name = match.group(1)
            if name.endswith("."):
                prefixes.add(name)
            else:
                literals.append((filename, name))
    resolved: set[str] = set()
    for filename, name in literals:
        if name in manifest_routes:
            resolved.add(name)
            continue
        matches = [prefix + name for prefix in prefixes if prefix + name in manifest_routes]
        if len(matches) == 1:
            resolved.add(matches[0])
        else:
            report.error("source", f"{filename} route name {name!r} is not assigned in the manifest")
    missing = sorted(manifest_routes - resolved)
    for name in missing:
        report.error("source", f"manifest web route {name!r} no longer exists in the route files")
    counts["web"] = len(resolved)

    # API resource closure.
    api_source = root / LARAVEL_DIR / "routes/api.php"
    expected_api: dict[str, dict[str, Any]] = {}
    text = ""
    if api_source.exists():
        text = api_source.read_text()
        resource_re = re.compile(
            r"\$resource\(\s*'([^']+)'\s*,\s*'([^']+)'\s*,\s*([A-Za-z0-9_\\]+)::class\s*,\s*'([^']+)'\s*(?:,\s*\[([^\]]*)\])?",
            re.S,
        )
        for match in resource_re.finditer(text):
            resource, param, _controller, _domain, actions_raw = match.groups()
            actions = re.findall(r"'([^']+)'", actions_raw or "")
            base_uri = f"/api/v1/{resource}"
            base_name = f"api.v1.{resource}"
            generated = {
                "index": (["GET", "HEAD"], base_uri),
                "show": (["GET", "HEAD"], f"{base_uri}/{{{param}}}"),
                "store": (["POST"], base_uri),
                "update": (["PATCH", "PUT"], f"{base_uri}/{{{param}}}"),
                "destroy": (["DELETE"], f"{base_uri}/{{{param}}}"),
            }
            for action in actions:
                generated[action] = (["POST"], f"{base_uri}/{{{param}}}/{action}")
            for operation, (methods, uri) in generated.items():
                expected_api[f"{base_name}.{operation}"] = {"methods": methods, "uri": uri}
    else:
        report.error("source", "missing route file routes/api.php")
    manifest_api = {
        entry.get("route"): entry
        for entry in manifest.get("api", {}).get("entries", [])
        if isinstance(entry, dict) and entry.get("kind") != "public-spec"
    }
    for route, expected in expected_api.items():
        entry = manifest_api.get(route)
        if entry is None:
            report.error("source", f"API route {route!r} is not assigned in the manifest")
            continue
        if sorted(as_list(entry.get("methods"))) != sorted(expected["methods"]):
            report.error("source", f"API route {route!r} methods differ from routes/api.php")
        if entry.get("uri") != expected["uri"]:
            report.error("source", f"API route {route!r} uri differs from routes/api.php")
    for route in sorted(set(manifest_api) - set(expected_api)):
        report.error("source", f"manifest API route {route!r} no longer exists in routes/api.php")
    manifest_public_specs = [
        entry
        for entry in manifest.get("api", {}).get("entries", [])
        if isinstance(entry, dict) and entry.get("kind") == "public-spec"
    ]
    source_has_openapi = "api.v1.openapi" in text and "v1/openapi.json" in text
    if source_has_openapi != (len(manifest_public_specs) == 1):
        report.error("source", "public OpenAPI spec route and manifest public-spec row disagree")
    if manifest_public_specs and manifest_public_specs[0].get("route") != "api.v1.openapi":
        report.error("source", "public API row must be api.v1.openapi")
    counts["api"] = len(expected_api)

    # MCP transport paths.
    mcp_source = root / LARAVEL_DIR / "routes/ai.php"
    source_transports: set[str] = set()
    if mcp_source.exists():
        source_transports = set(re.findall(r"Mcp::web\(\s*'([^']+)'", mcp_source.read_text()))
        source_transports = {"/" + value.lstrip("/") for value in source_transports}
    manifest_transports = {
        entry.get("uri")
        for entry in manifest.get("mcp", {}).get("transports", [])
        if isinstance(entry, dict)
    }
    for uri in sorted(source_transports - manifest_transports):
        report.error("source", f"MCP transport {uri!r} is not assigned in the manifest")
    for uri in sorted(manifest_transports - source_transports):
        report.error("source", f"manifest MCP transport {uri!r} no longer exists in routes/ai.php")
    counts["mcp"] = len(source_transports)

    # Commands.
    command_dir = root / LARAVEL_DIR / "app/Console/Commands"
    source_commands: set[str] = set()
    if command_dir.exists():
        for path in command_dir.rglob("*.php"):
            match = re.search(r"\$signature\s*=\s*'([^']+)'", path.read_text(), re.S)
            if match:
                source_commands.add(match.group(1).split()[0])
    manifest_commands = {
        entry.get("signature")
        for entry in manifest.get("jobs", {}).get("commands", [])
        if isinstance(entry, dict)
    }
    for signature in sorted(source_commands - manifest_commands):
        report.error("source", f"command {signature!r} is not assigned in the manifest")
    for signature in sorted(manifest_commands - source_commands):
        report.error("source", f"manifest command {signature!r} no longer exists")
    counts["commands"] = len(source_commands)

    # Schedules.
    schedule_file = root / LARAVEL_DIR / "routes/console.php"
    source_schedules: set[str] = set()
    if schedule_file.exists():
        source_schedules = set(re.findall(r"Schedule::command\(\s*'([^']+)'", schedule_file.read_text()))
    manifest_schedules = {
        entry.get("signature")
        for entry in manifest.get("jobs", {}).get("schedules", [])
        if isinstance(entry, dict)
    }
    for signature in sorted(source_schedules - manifest_schedules):
        report.error("source", f"schedule {signature!r} is not assigned in the manifest")
    for signature in sorted(manifest_schedules - source_schedules):
        report.error("source", f"manifest schedule {signature!r} no longer exists")
    counts["schedules"] = len(source_schedules)

    # Queued jobs.
    jobs_dir = root / LARAVEL_DIR / "app/Jobs"
    source_jobs: set[str] = set()
    if jobs_dir.exists():
        for path in jobs_dir.rglob("*.php"):
            match = re.search(r"class\s+(\w+)\s+implements[^{]*ShouldQueue", path.read_text(), re.S)
            if match:
                source_jobs.add(match.group(1))
    manifest_jobs = {
        entry.get("class")
        for entry in manifest.get("jobs", {}).get("queued_jobs", [])
        if isinstance(entry, dict)
    }
    for job in sorted(source_jobs - manifest_jobs):
        report.error("source", f"queued job {job!r} is not assigned in the manifest")
    for job in sorted(manifest_jobs - source_jobs):
        report.error("source", f"manifest queued job {job!r} no longer exists")
    counts["queued_jobs"] = len(source_jobs)

    # Company feature flags assigned to functional features.
    source_flags: set[str] = set()
    company_model = root / LARAVEL_DIR / "app/Models/Company.php"
    if company_model.exists():
        source_flags |= set(re.findall(r"features_[a-z_]+", company_model.read_text()))
    migrations_dir = root / LARAVEL_DIR / "database/migrations"
    if migrations_dir.exists():
        for path in migrations_dir.glob("*.php"):
            source_flags |= set(re.findall(r"features_[a-z_]+", path.read_text()))
    manifest_flags: set[str] = set()
    for entry in manifest.get("features", {}).get("entries", []):
        if isinstance(entry, dict):
            manifest_flags.update(as_list(entry.get("flags")))
    for flag in sorted(source_flags - manifest_flags):
        report.error("source", f"company feature flag {flag!r} is not assigned to a feature row")
    for flag in sorted(manifest_flags - source_flags):
        report.error("source", f"manifest feature flag {flag!r} no longer exists")
    counts["feature_flags"] = len(source_flags)

    # MCP classes and server membership.
    def classes_in(directory: Path) -> set[str]:
        return {path.stem for path in directory.glob("*.php")} if directory.exists() else set()

    read_classes = classes_in(root / LARAVEL_DIR / "app/Mcp/Tools")
    write_classes = classes_in(root / LARAVEL_DIR / "app/Mcp/Tools/Write")
    resource_classes = classes_in(root / LARAVEL_DIR / "app/Mcp/Resources")
    prompt_classes = classes_in(root / LARAVEL_DIR / "app/Mcp/Prompts")
    manifest_tools = {
        str(entry.get("source", "")).split("\\")[-1]
        for entry in manifest.get("mcp", {}).get("tools", [])
        if isinstance(entry, dict)
    }
    manifest_resources = {
        str(entry.get("source", "")).split("\\")[-1]
        for entry in manifest.get("mcp", {}).get("resources", [])
        if isinstance(entry, dict)
    }
    manifest_prompts = {
        str(entry.get("source", "")).split("\\")[-1]
        for entry in manifest.get("mcp", {}).get("prompts", [])
        if isinstance(entry, dict)
    }
    for label, source_classes, manifest_classes in (
        ("MCP read tool", read_classes, manifest_tools - write_classes),
        ("MCP write tool", write_classes, manifest_tools & write_classes),
        ("MCP resource", resource_classes, manifest_resources),
        ("MCP prompt", prompt_classes, manifest_prompts),
    ):
        for cls in sorted(source_classes - manifest_classes):
            report.error("source", f"{label} {cls!r} is not assigned in the manifest")
        for cls in sorted(manifest_classes - source_classes):
            report.error("source", f"manifest {label.lower()} {cls!r} no longer exists")
    counts["mcp_tools"] = len(read_classes) + len(write_classes)
    counts["mcp_resources"] = len(resource_classes)
    counts["mcp_prompts"] = len(prompt_classes)

    def server_classes(filename: str, property_name: str) -> set[str]:
        path = root / LARAVEL_DIR / f"app/Mcp/Servers/{filename}"
        if not path.exists():
            return set()
        text = path.read_text()
        match = re.search(rf"protected array \${property_name} = \[(.*?)\];", text, re.S)
        if not match:
            return set()
        return set(re.findall(r"(\w+)::class", match.group(1)))

    for server_key, filename, properties in (
        ("mcp.server.business-qa", "BusinessQaServer.php", ("tools", "resources", "prompts")),
        ("mcp.server.business-actions", "BusinessActionsServer.php", ("tools",)),
    ):
        expected_by_property = {
            "tools": {
                str(entry.get("source", "")).split("\\")[-1]
                for entry in manifest.get("mcp", {}).get("tools", [])
                if isinstance(entry, dict) and entry.get("server") == server_key
            },
            "resources": {
                str(entry.get("source", "")).split("\\")[-1]
                for entry in manifest.get("mcp", {}).get("resources", [])
                if isinstance(entry, dict) and entry.get("server") == server_key
            },
            "prompts": {
                str(entry.get("source", "")).split("\\")[-1]
                for entry in manifest.get("mcp", {}).get("prompts", [])
                if isinstance(entry, dict) and entry.get("server") == server_key
            },
        }
        for property_name in properties:
            registered = server_classes(filename, property_name)
            if registered != expected_by_property[property_name]:
                missing = sorted(registered - expected_by_property[property_name])
                extra = sorted(expected_by_property[property_name] - registered)
                if missing:
                    report.error("source", f"{server_key} registers unassigned {property_name}: {missing}")
                if extra:
                    report.error("source", f"{server_key} manifest {property_name} not registered: {extra}")

    return counts


def audit_runtime_web_routes(manifest: dict[str, Any], rows: list[dict[str, Any]], root: Path, report: Report) -> None:
    by_name: dict[str, list[dict[str, Any]]] = {}
    redirects = set()
    for row in rows:
        if row.get("name"):
            by_name.setdefault(row["name"], []).append(row)
        elif row.get("action") == r"Illuminate\Routing\RedirectController":
            redirects.add("/" + row["uri"].lstrip("/"))

    for route in manifest["web"]["entries"]:
        if not isinstance(route, dict) or not route.get("route"):
            continue
        matches = by_name.get(route["route"], [])
        if len(matches) != 1:
            report.error("runtime", f"{route['route']}: expected one registered route, found {len(matches)}")
            continue
        actual = matches[0]
        uri = "/" + actual["uri"].lstrip("/")
        methods = set(actual["method"].split("|"))
        if uri != route.get("uri") or methods != set(route.get("methods", [])):
            report.error("runtime", f"{route['route']}: expected {route.get('methods')} {route.get('uri')}, found {sorted(methods)} {uri}")

    named_paths = {route["uri"] for route in manifest["web"]["entries"]}
    expected_redirects = {route["from"]: route["to"] for route in manifest["redirects"]["entries"] if route["from"] not in named_paths}
    if redirects != expected_redirects.keys():
        report.error("runtime", f"unnamed Laravel redirects changed: expected {sorted(expected_redirects)}, found {sorted(redirects)}")
    declared_redirects = {}
    for filename in manifest["coverage"]["source"]["web_route_files"]:
        source = (root / LARAVEL_DIR / filename).read_text()
        for uri, target in re.findall(r"Route::redirect\(\s*'([^']+)'\s*,\s*'([^']+)'", source):
            declared_redirects["/" + uri.lstrip("/")] = "/" + target.lstrip("/")
    for uri, target in expected_redirects.items():
        if declared_redirects.get(uri) != target:
            report.error("runtime", f"{uri}: redirect target differs from {target}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--manifest", default="migration/parity-manifest.yaml")
    parser.add_argument("--root", default=".", help="repository root (default: cwd)")
    parser.add_argument("--runtime-routes", type=Path, help="compare web route URIs and methods with php artisan route:list --json output")
    parser.add_argument(
        "--release",
        action="store_true",
        help="enforce release proof: all release-blocking rows verified, tests/evidence present, fixtures available",
    )
    parser.add_argument(
        "--no-source-audit",
        action="store_true",
        help="skip comparison against routes/commands/schedules/jobs source files",
    )
    args = parser.parse_args()

    root = Path(args.root).resolve()
    manifest_path = root / args.manifest
    if not manifest_path.exists():
        print(f"ERROR: manifest not found: {manifest_path}", file=sys.stderr)
        return 1

    try:
        manifest = yaml.safe_load(manifest_path.read_text())
    except yaml.YAMLError as exc:
        print(f"ERROR: invalid YAML: {exc}", file=sys.stderr)
        return 1
    if not isinstance(manifest, dict):
        print("ERROR: manifest root must be a mapping", file=sys.stderr)
        return 1

    report = Report()
    summary, _entries = validate_structure(manifest, root, args.release, report)
    source_counts: dict[str, int] = {}
    if not args.no_source_audit:
        source_counts = source_audit(manifest, root, report)
    if args.runtime_routes:
        try:
            rows = json.loads(args.runtime_routes.read_text())
            if not isinstance(rows, list) or not all(isinstance(row, dict) for row in rows):
                raise ValueError("expected a JSON list of route objects")
            audit_runtime_web_routes(manifest, rows, root, report)
        except (OSError, ValueError, KeyError, TypeError) as exc:
            report.error("runtime", f"cannot audit web routes: {exc}")

    print(f"Manifest: {manifest_path.relative_to(root) if manifest_path.is_relative_to(root) else manifest_path}")
    expected = summary["expected"]
    actual = summary["actual"]
    print("Coverage:")
    for key in expected:
        marker = "ok" if actual.get(key) == expected[key] else "MISMATCH"
        print(f"  {key:22} {actual.get(key, 0):>4} / {expected[key]:<4} {marker}")
    if source_counts:
        print("Source audit:")
        for key, value in source_counts.items():
            print(f"  {key:22} {value:>4}")
    print(
        "Rows: "
        + ", ".join(f"{key}={value}" for key, value in summary["statuses"].items())
        + f"; release_blockers={summary['release_blockers']}"
        + f"; unique_keys={summary['unique_keys']}"
        + f"; planned_tests={summary['unique_tests']}"
        + f"; fixtures={summary['fixtures']}"
    )
    if args.release:
        print("Mode: release proof gate")
    else:
        print("Mode: Phase 0 structural validation (planned tests need not exist)")

    for warning in report.warnings:
        print(f"WARNING: {warning}", file=sys.stderr)
    if report.errors:
        for error in report.errors:
            print(f"ERROR: {error}", file=sys.stderr)
        print(f"FAIL: {len(report.errors)} error(s)", file=sys.stderr)
        return 1
    print("PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
