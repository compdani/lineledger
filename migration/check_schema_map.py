#!/usr/bin/env python3
"""Check the PocketBase schema map against the inventory and an optional SQLite catalog."""

import argparse
import json
import re
from collections import Counter
from pathlib import Path

import yaml


ROOT = Path(__file__).resolve().parent.parent
POSTING_TABLES = {"accounts", "journal_entries", "journal_lines"}
DISPOSITIONS = {"collection", "phase1", "native", "replacement", "retire"}


def check_coverage(label, mapped, expected):
    missing = expected - mapped
    extra = mapped - expected
    if missing or extra:
        raise ValueError(f"{label}: missing {sorted(missing)}, unexpected {sorted(extra)}")


def validate_document(document, catalog=None):
    inventory = (ROOT / "docs/laravel-php-functionality-inventory.md").read_text()
    inventory_tables = inventory.split("### Complete table list\n", 1)[1].split("\n---", 1)[0]
    tables = document["source_tables"]
    check_coverage("inventory tables", set(tables), set(re.findall(r"`([a-z_0-9]+)`", inventory_tables)))

    model_files = {path.stem for path in (ROOT / "old/app/Models").rglob("*.php")}
    models = Counter(model for table in tables.values() for model in table.get("models", []))
    check_coverage("model files", set(models), model_files)
    duplicates = [model for model, count in models.items() if count != 1]
    if duplicates:
        raise ValueError(f"models assigned multiple times: {duplicates}")
    for source, table in tables.items():
        disposition = table["disposition"]
        if disposition not in DISPOSITIONS:
            raise ValueError(f"{source}: unknown disposition {disposition!r}")
        target = table["target"]
        if disposition == "retire":
            if target is not None or not table.get("note"):
                raise ValueError(f"{source}: retirement requires a note and null target")
        else:
            targets = target if isinstance(target, list) else [target]
            if not targets or not all(isinstance(t, str) and re.fullmatch(r"[a-z_][a-z_0-9]*", t) for t in targets):
                raise ValueError(f"{source}: invalid target {target!r}")
            if disposition != "collection" and not table.get("note"):
                raise ValueError(f"{source}: missing disposition rationale")

    collections = document["posting"]["collections"]
    check_coverage("posting collections", set(collections), POSTING_TABLES)
    if catalog is not None:
        check_coverage("SQLite tables", set(tables), set(catalog))

    total_fields = 0
    for table, collection in collections.items():
        fields = collection["fields"]
        total_fields += len(fields)
        target_fields = [field["target"] for field in fields.values()] + list(collection.get("derived_fields", {}))
        if len(set(target_fields)) != len(target_fields):
            raise ValueError(f"{table}: duplicate target field")
        for fields_in_index in (index for group in collection["indexes"].values() for index in group):
            if not fields_in_index or set(fields_in_index) - set(target_fields):
                raise ValueError(f"{table}: invalid index {fields_in_index!r}")
        for name, field in fields.items():
            if type(field["source_nullable"]) is not bool:
                raise ValueError(f"{table}.{name}: missing boolean source nullability")
            if field["kind"] == "relation" and field["collection"] not in tables:
                raise ValueError(f"{table}.{name}: relation target missing from source table map")
        if catalog is not None:
            actual = {column["name"]: column for column in catalog[table]}
            check_coverage(f"{table} columns", set(fields), set(actual))
            for name, field in fields.items():
                if field["source_nullable"] != actual[name]["nullable"]:
                    raise ValueError(f"{table}.{name}: source nullability differs from SQLite")
    return len(tables), len(models), total_fields


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--catalog", type=Path, help="JSON object mapping SQLite tables to Laravel Schema::getColumns output")
    args = parser.parse_args()
    try:
        document = yaml.safe_load((ROOT / "migration/schema-map.yaml").read_text())
        catalog = json.loads(args.catalog.read_text()) if args.catalog else None
        tables, models, fields = validate_document(document, catalog)
    except (OSError, KeyError, TypeError, ValueError, yaml.YAMLError) as error:
        parser.exit(1, f"schema map: {error}\n")
    print(f"Schema map valid: {tables} tables, {models} models, {fields} mapped posting columns.")


if __name__ == "__main__":
    main()
