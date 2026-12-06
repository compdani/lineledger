-- SQLite objects that are not managed by PocketBase collection metadata.

CREATE INDEX idx_audit_journal_after ON ll_audit_rows (company, json_extract(payload, '$.journal_after.entry.record_id'));

CREATE INDEX idx_audit_journal_entry ON ll_audit_rows (company, json_extract(payload, '$.journal_entry_id'));

CREATE INDEX idx_audit_journal_public ON ll_audit_rows (company, json_extract(payload, '$.journal_id'));

CREATE INDEX idx_audit_journal_resource ON ll_audit_rows (company, resource_type, resource_id);

CREATE TRIGGER prune_report_section_accounts
AFTER UPDATE OF type, subtype, cash_flow_activity ON accounts
WHEN OLD.type IS NOT NEW.type OR OLD.subtype IS NOT NEW.subtype
	OR OLD.cash_flow_activity IS NOT NEW.cash_flow_activity
BEGIN
	UPDATE report_sections
	SET settings = (
		SELECT json_group_array(json(CASE
			WHEN json_extract(section.value, '$.group_key') IS NOT
CASE report_sections.statement
	WHEN 'balance-sheet' THEN CASE WHEN NEW.type IN ('asset', 'liability', 'equity') THEN NEW.subtype END
	WHEN 'income-statement' THEN CASE
		WHEN NEW.subtype IN ('cost_of_goods_sold', 'cogs') THEN 'cogs'
		WHEN NEW.type IN ('income', 'expense') THEN NEW.type END
	WHEN 'cash-flow' THEN CASE
		WHEN NEW.subtype = 'bank' OR NEW.type IN ('income', 'expense') THEN NULL
		WHEN NEW.cash_flow_activity IN ('operating', 'investing', 'financing') THEN NEW.cash_flow_activity
		WHEN NEW.subtype IN ('fixed_asset', 'other_asset') THEN 'investing'
		WHEN NEW.subtype IN ('long_term_liability', 'other_liability', 'equity', 'retained_earnings',
			'unrestricted_net_assets', 'restricted_net_assets', 'endowment_net_assets') THEN 'financing'
		WHEN NEW.type = 'equity' THEN 'financing'
		WHEN NEW.type IN ('asset', 'liability') THEN 'operating' END
END
AND EXISTS (SELECT 1 FROM json_each(section.value, '$.accounts') WHERE value = NEW.public_id)
			THEN json_set(section.value, '$.accounts', json((
SELECT json_group_array(value) FROM json_each(section.value, '$.accounts') WHERE value IS NOT NEW.public_id
			)))
			ELSE section.value END))
		FROM json_each(report_sections.settings) section
	)
	WHERE company = NEW.company AND EXISTS (
		SELECT 1 FROM json_each(report_sections.settings) section, json_each(section.value, '$.accounts') member
		WHERE member.value = NEW.public_id
	);
END;

CREATE TRIGGER "trg_ll_audit_rows_insert_guard"
BEFORE INSERT ON "ll_audit_rows"
BEGIN
	SELECT CASE
		WHEN typeof(NEW."company") != 'text' OR length(trim(NEW."company")) = 0
		THEN RAISE(ABORT, 'll_audit_rows requires a non-empty company')
	END;
	SELECT CASE
		WHEN typeof(NEW."sequence") != 'integer' OR NEW."sequence" < 1 OR NEW."sequence" > 9007199254740991
		THEN RAISE(ABORT, 'll_audit_rows sequence must be a bounded positive integer')
	END;
	SELECT CASE
		WHEN typeof(NEW."envelope_version") != 'integer' OR NEW."envelope_version" < 1 OR NEW."envelope_version" > 65535
		THEN RAISE(ABORT, 'll_audit_rows envelope_version must be a bounded positive integer')
	END;
	SELECT CASE
		WHEN typeof(NEW."previous_hash") != 'text' OR length(NEW."previous_hash") != 64 OR NEW."previous_hash" GLOB '*[^0-9a-f]*'
		THEN RAISE(ABORT, 'll_audit_rows previous_hash must be 64 lowercase hex characters')
	END;
	SELECT CASE
		WHEN typeof(NEW."row_hash") != 'text' OR length(NEW."row_hash") != 64 OR NEW."row_hash" GLOB '*[^0-9a-f]*'
		THEN RAISE(ABORT, 'll_audit_rows row_hash must be 64 lowercase hex characters')
	END;
	SELECT CASE
		WHEN typeof(NEW."hash_input") != 'text' OR length(NEW."hash_input") = 0
		THEN RAISE(ABORT, 'll_audit_rows hash_input is required')
	END;
	SELECT CASE
		WHEN NEW."sequence" != COALESCE((SELECT MAX("sequence") FROM "ll_audit_rows" WHERE "company" = NEW."company"), 0) + 1
		THEN RAISE(ABORT, 'll_audit_rows sequence must increment sequentially per company')
	END;
	SELECT CASE
		WHEN NEW."sequence" = 1 AND NEW."previous_hash" != '0000000000000000000000000000000000000000000000000000000000000000'
		THEN RAISE(ABORT, 'll_audit_rows sequence 1 must reference the genesis hash')
	END;
	SELECT CASE
		WHEN NEW."sequence" > 1 AND NEW."previous_hash" != COALESCE(
			(SELECT "row_hash" FROM "ll_audit_rows" WHERE "company" = NEW."company" AND "sequence" = NEW."sequence" - 1),
			''
		)
		THEN RAISE(ABORT, 'll_audit_rows previous_hash must match the prior row_hash for the company')
	END;
END;

CREATE TRIGGER "trg_ll_audit_rows_no_delete"
BEFORE DELETE ON "ll_audit_rows"
BEGIN
	SELECT RAISE(ABORT, 'll_audit_rows is append-only: deletes are forbidden');
END;

CREATE TRIGGER "trg_ll_audit_rows_no_update"
BEFORE UPDATE ON "ll_audit_rows"
BEGIN
	SELECT RAISE(ABORT, 'll_audit_rows is append-only: updates are forbidden');
END;
