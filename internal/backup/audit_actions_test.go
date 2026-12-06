package backup

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This list is the audit-action decision table. A new audit.Append or
// writeDocumentAuditRow action literal, or a new auditAction* constant, fails
// TestEveryAuditActionAndPayloadKeyIsClassified until it is added here.
var knownAuditActions = map[string]bool{
	"bill.created":                            true,
	"bill.deleted":                            true,
	"bill.updated":                            true,
	"bill_payment.created":                    true,
	"bill_payment.deleted":                    true,
	"bill_payment.updated":                    true,
	"cheque.created":                          true,
	"cheque.deleted":                          true,
	"credit_memo.created":                     true,
	"credit_memo.updated":                     true,
	"customer_receipt.created":                true,
	"customer_receipt.deleted":                true,
	"customer_receipt.updated":                true,
	"deposit.created":                         true,
	"deposit.deleted":                         true,
	"invoice.created":                         true,
	"invoice.updated":                         true,
	"journal_line.created":                    true,
	"journal_line.updated":                    true,
	"sales_order.created":                     true,
	"sales_order.deleted":                     true,
	"sales_order.updated":                     true,
	"tax_return.created":                      true,
	"tax_return.deleted":                      true,
	"tax_return.updated":                      true,
	"tax_return_payment.created":              true,
	"tax_return_payment.deleted":              true,
	"tax_return_payment.updated":              true,
	"account.cash_flow_activity_updated":      true,
	"account.created":                         true,
	"company.inventory_defaults_backfilled":   true,
	"account.deleted":                         true,
	"account.merged":                          true,
	"account.updated":                         true,
	"asset.created":                           true,
	"asset.deleted":                           true,
	"asset.depreciated":                       true,
	"asset.disposed":                          true,
	"asset.updated":                           true,
	"asset_category.created":                  true,
	"asset_category.deleted":                  true,
	"asset_category.updated":                  true,
	"attachment.deleted":                      true,
	"attachment.uploaded":                     true,
	"bank_import_profile.created":             true,
	"bank_import_profile.deleted":             true,
	"bank_reconciliation.cancelled":           true,
	"bank_reconciliation.completed":           true,
	"bank_reconciliation.details_updated":     true,
	"bank_reconciliation.started":             true,
	"bank_reconciliation.undone":              true,
	"bank_reconciliation.updated":             true,
	"bank_rule.created":                       true,
	"bank_rule.deleted":                       true,
	"bank_rule.updated":                       true,
	"bank_statement_import.committed":         true,
	"bank_statement_import.matched":           true,
	"bank_statement_import.matches_confirmed": true,
	"bank_statement_import.remapped":          true,
	"bank_statement_import.staged":            true,
	"bank_statement_line.recorded":            true,
	"bank_statement_line.split":               true,
	"bill.posted":                             true,
	"bill.reconciled":                         true,
	"bill.reposted":                           true,
	"bill.voided":                             true,
	"bill_payment.posted":                     true,
	"bill_payment.reposted":                   true,
	"bill_payment.voided":                     true,
	"cheque.posted":                           true,
	"cheque.reposted":                         true,
	"cheque.saved":                            true,
	"cheque.updated":                          true,
	"cheque.voided":                           true,
	"classification.created":                  true,
	"classification.deleted":                  true,
	"classification.updated":                  true,
	"company_currency.enabled":                true,
	"contact.created":                         true,
	"contact.deleted":                         true,
	"contact.merged":                          true,
	"contact.updated":                         true,
	"credit_memo.deleted":                     true,
	"credit_memo.posted":                      true,
	"credit_memo.reposted":                    true,
	"credit_memo.voided":                      true,
	"currency_revaluation.posted":             true,
	"customer_receipt.posted":                 true,
	"customer_receipt.reposted":               true,
	"customer_receipt.voided":                 true,
	"deposit.posted":                          true,
	"deposit.reposted":                        true,
	"deposit.saved":                           true,
	"deposit.updated":                         true,
	"deposit.voided":                          true,
	"document_folder.deleted":                 true,
	"document_folder.saved":                   true,
	"donation.posted":                         true,
	"donation.voided":                         true,
	"exchange_rate.upserted":                  true,
	"expense.created":                         true,
	"expense.deleted":                         true,
	"expense.posted":                          true,
	"expense.updated":                         true,
	"expense.voided":                          true,
	"fund.created":                            true,
	"fund.deleted":                            true,
	"fund.updated":                            true,
	"grant.posted":                            true,
	"grant.recognized":                        true,
	"grant.voided":                            true,
	"inbox_item.dismissed":                    true,
	"inbox_item.failed":                       true,
	"inbox_item.promoted":                     true,
	"integrity.payment_cache_repaired":        true,
	"inbox_item.staged":                       true,
	"invoice.deleted":                         true,
	"invoice.posted":                          true,
	"invoice.reconciled":                      true,
	"invoice.reposted":                        true,
	"invoice.voided":                          true,
	"item.created":                            true,
	"item.deleted":                            true,
	"item.updated":                            true,
	"item_category.created":                   true,
	"journal_entry.created":                   true,
	"journal_entry.deleted":                   true,
	"journal_entry.posted":                    true,
	"journal_entry.reversed":                  true,
	"journal_entry.updated":                   true,
	"journal_entry.voided":                    true,
	"journal_line.deleted":                    true,
	"location.created":                        true,
	"location.deleted":                        true,
	"location.updated":                        true,
	"mcp.oauth_authorized":                    true,
	"mcp.oauth_revoked":                       true,
	"mcp.proposal_confirmed":                  true,
	"mcp.proposal_created":                    true,
	"opening_balance.applied":                 true,
	"pay_run.posted":                          true,
	"pay_run.voided":                          true,
	"payment_method.created":                  true,
	"payment_method.deleted":                  true,
	"payment_method.updated":                  true,
	"payment_term.created":                    true,
	"payment_term.deleted":                    true,
	"payment_term.updated":                    true,
	"payroll_cheque.posted":                   true,
	"payroll_cheque.voided":                   true,
	"payroll_profile.saved":                   true,
	"payroll_recurring_items.saved":           true,
	"period.lock_overridden":                  true,
	"period.lock_changed":                     true,
	"purchase_order.received":                 true,
	"quickbooks.replay_canceled":              true,
	"quickbooks.replay_completed":             true,
	"quickbooks.replay_failed":                true,
	"quickbooks.replay_started":               true,
	"quickbooks_migration.abandoned":          true,
	"quickbooks_migration.finalized":          true,
	"quickbooks_migration.rolled_back":        true,
	"sales_receipt.deleted":                   true,
	"sales_receipt.posted":                    true,
	"sales_receipt.reposted":                  true,
	"sales_receipt.voided":                    true,
	"stock_adjustment.created":                true,
	"stock_adjustment.deleted":                true,
	"stock_adjustment.posted":                 true,
	"stock_adjustment.updated":                true,
	"stock_adjustment.voided":                 true,
	"tax_agency.created":                      true,
	"tax_agency.deleted":                      true,
	"tax_agency.updated":                      true,
	"tax_code.created":                        true,
	"tax_code.deleted":                        true,
	"tax_code.updated":                        true,
	"tax_return.delete":                       true,
	"tax_return.filed":                        true,
	"tax_return.prepared":                     true,
	"tax_return.save":                         true,
	"tax_return.voided":                       true,
	"tax_return_payment.delete":               true,
	"tax_return_payment.post":                 true,
	"tax_return_payment.posted":               true,
	"tax_return_payment.voided":               true,
	"tax_return_payment.save":                 true,
	"time_entry.approved":                     true,
	"time_entry.created":                      true,
	"time_entry.deleted":                      true,
	"time_entry.rejected":                     true,
	"time_entry.updated":                      true,
	"time_off_request.approved":               true,
	"time_off_request.cancelled":              true,
	"time_off_request.denied":                 true,
	"time_off_request.manager_approved":       true,
	"time_off_request.submitted":              true,
	"time_off_request.updated":                true,
	"transfer.posted":                         true,
	"transfer.voided":                         true,
	"vendor_credit.posted":                    true,
	"vendor_credit.reposted":                  true,
	"vendor_credit.voided":                    true,

	"quickbooks_migration.backup_configuration_linked": true,
	"quickbooks_migration.backup_directory_linked":     true,
}

// Keys that an audit payload may contain without naming a record reference.
// The remapper leaves them untouched; a new key in an audit writer fails the
// classification test until it is added here.
var literalAuditKeys = map[string]bool{
	"is_active":                          true,
	"role":                               true,
	"sha256":                             true,
	"source_parent_id":                   true,
	"absorbed":                           true,
	"confirmation":                       true,
	"action":                             true,
	"dates":                              true,
	"form":                               true,
	"lock_date":                          true,
	"mode":                               true,
	"actor":                              true,
	"adjustment_date":                    true,
	"adjustment_no":                      true,
	"after":                              true,
	"amount_cents":                       true,
	"as_of_date":                         true,
	"asset_no":                           true,
	"attempts":                           true,
	"committed":                          true,
	"skipped":                            true,
	"message":                            true,
	"errors":                             true,
	"summary":                            true,
	"job_id":                             true,
	"attributes":                         true,
	"award_amount_cents":                 true,
	"bank_account_id":                    true,
	"base_code":                          true,
	"before":                             true,
	"bill_id":                            true,
	"bill_no":                            true,
	"changes":                            true,
	"cheque_no":                          true,
	"code":                               true,
	"contact_id":                         true,
	"costing":                            true,
	"credit_cents":                       true,
	"credit_memo_no":                     true,
	"debit_cents":                        true,
	"deferred":                           true,
	"deposit_date":                       true,
	"deposit_no":                         true,
	"document_id":                        true,
	"document_type":                      true,
	"donation_no":                        true,
	"entry_id":                           true,
	"error":                              true,
	"expense_date":                       true,
	"file_count":                         true,
	"from":                               true,
	"gain_loss_cents":                    true,
	"generated_entries":                  true,
	"grant_no":                           true,
	"gross_cents":                        true,
	"expected_cents":                     true,
	"actual_cents":                       true,
	"id":                                 true,
	"invoice_id":                         true,
	"invoice_no":                         true,
	"is_restricted":                      true,
	"item_count":                         true,
	"journal_after":                      true,
	"journal_before":                     true,
	"journal_entry":                      true,
	"journal_entry_id":                   true,
	"journal_id":                         true,
	"liability_account_id":               true,
	"line_count":                         true,
	"lines":                              true,
	"merged_into":                        true,
	"mime_type":                          true,
	"mode_from":                          true,
	"mode_to":                            true,
	"moved":                              true,
	"name":                               true,
	"net_cents":                          true,
	"net_tax_cents":                      true,
	"new_status":                         true,
	"original_filename":                  true,
	"parent_id":                          true,
	"pay_frequency":                      true,
	"pay_run_no":                         true,
	"payee_name":                         true,
	"payment_no":                         true,
	"period":                             true,
	"period_end":                         true,
	"period_start":                       true,
	"po_no":                              true,
	"proceeds_cents":                     true,
	"promoted_document_id":               true,
	"promoted_type":                      true,
	"public_id":                          true,
	"quote_code":                         true,
	"rate":                               true,
	"rate_date":                          true,
	"rate_snapshot":                      true,
	"reason":                             true,
	"receipt_no":                         true,
	"recognized_to_date_cents":           true,
	"reconciled_cents":                   true,
	"reconciled_total_cents":             true,
	"record_id":                          true,
	"reference":                          true,
	"refund":                             true,
	"released":                           true,
	"removed_entries":                    true,
	"reversal_id":                        true,
	"sales_receipt_no":                   true,
	"scopes":                             true,
	"settlement_account":                 true,
	"size_bytes":                         true,
	"skipped_days_with_existing_entries": true,
	"sku":                                true,
	"source":                             true,
	"status":                             true,
	"subtotal_cents":                     true,
	"system":                             true,
	"tax_agency_id":                      true,
	"tax_cents":                          true,
	"tax_return_no":                      true,
	"to":                                 true,
	"tool":                               true,
	"total_cents":                        true,
	"transfer_no":                        true,
	"type":                               true,
	"vendor_credit_date":                 true,
	"vendor_credit_no":                   true,
	"viewer_count":                       true,
	"voided_at":                          true,
}

func TestEveryAuditActionAndPayloadKeyIsClassified(t *testing.T) {
	actions, keys := scanAuditWriters(t)
	for action := range actions {
		if !knownAuditActions[action] {
			t.Errorf("audit action %q has no remap entry", action)
		}
	}
	rules := auditFieldRules("")
	for key := range keys {
		if _, ok := rules[key]; ok {
			continue
		}
		if !literalAuditKeys[key] {
			t.Errorf("audit payload key %q has no remap entry", key)
		}
	}
	// Pin the table for the id-bearing keys the remapper rewrites.
	for key, table := range map[string]string{
		"account_id": "accounts", "bank_account_id": "accounts", "liability_account_id": "accounts",
		"contact_id": "contacts", "tax_code_id": "tax_codes", "tax_agency_id": "tax_agencies",
		"journal_id": "journal_entries", "journal_entry_id": "journal_entries", "reversal_id": "journal_entries",
		"journal_line_id": "journal_lines", "bill_id": "bills", "invoice_id": "invoices",
		"source_import_id": "bank_statement_imports",
	} {
		rule, ok := rules[key]
		if !ok || rule.kind != refPublic || rule.table != table {
			t.Errorf("%s maps to %+v, want public %s", key, rule, table)
		}
	}
	if rule, ok := rules["journal_entry"]; !ok || rule.kind != refRecord || rule.table != "journal_entries" {
		t.Errorf("journal_entry maps to %+v, want a journal_entries record", rule)
	}
}

func scanAuditWriters(t *testing.T) (map[string]bool, map[string]bool) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	fset := gotoken.NewFileSet()
	consts := map[string]string{}
	var files []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	parsed := map[string]*ast.File{}
	for _, path := range files {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		parsed[path] = file
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range spec.Names {
				if i >= len(spec.Values) {
					continue
				}
				if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == gotoken.STRING {
					if value, err := strconv.Unquote(lit.Value); err == nil {
						consts[name.Name] = value
					}
				}
			}
			return true
		})
	}
	actions, keys := map[string]bool{}, map[string]bool{}
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := callName(call.Fun)
			switch {
			case strings.HasSuffix(name, "audit.Append"):
				if len(call.Args) != 2 {
					return true
				}
				lit, ok := call.Args[1].(*ast.CompositeLit)
				if !ok {
					return true
				}
				for _, elt := range lit.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					switch callName(kv.Key) {
					case "Action":
						if action := resolveAction(kv.Value, consts); action != "" {
							actions[action] = true
						}
					case "Payload":
						collectLiteralKeys(kv.Value, keys)
					}
				}
			case name == "saveObservedDocument", name == "saveObservedDraft", strings.HasSuffix(name, "WriteObservedDeletion"):
				if len(call.Args) == 4 {
					if resource := resolveAction(call.Args[3], nil); resource != "" {
						if strings.HasSuffix(name, "WriteObservedDeletion") {
							actions[resource+".deleted"] = true
						} else {
							actions[resource+".created"], actions[resource+".updated"] = true, true
						}
					}
				}
			case strings.HasSuffix(name, "writeDocumentAuditRow"), strings.HasSuffix(name, "writeBankReconciliationAudit"):
				if len(call.Args) < 4 {
					return true
				}
				if action := resolveAction(call.Args[3], consts); action != "" {
					actions[action] = true
				}
				if len(call.Args) >= 7 {
					collectLiteralKeys(call.Args[6], keys)
				}
			}
			return true
		})
	}
	for name, value := range consts {
		if strings.HasPrefix(name, "auditAction") {
			actions[value] = true
		}
	}
	return actions, keys
}

func resolveAction(expr ast.Expr, consts map[string]string) string {
	switch node := expr.(type) {
	case *ast.BasicLit:
		value, err := strconv.Unquote(node.Value)
		if err == nil {
			return value
		}
	case *ast.Ident:
		return consts[node.Name]
	}
	return ""
}

func callName(expr ast.Expr) string {
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.SelectorExpr:
		return callName(node.X) + "." + node.Sel.Name
	}
	return ""
}

func collectLiteralKeys(expr ast.Expr, out map[string]bool) {
	ast.Inspect(expr, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if lit, ok := kv.Key.(*ast.BasicLit); ok && lit.Kind == gotoken.STRING {
			if value, err := strconv.Unquote(lit.Value); err == nil {
				out[value] = true
			}
		}
		return true
	})
}
