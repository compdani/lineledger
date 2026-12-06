package ledger_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// Every relation to contacts must move with a merge, so a new one cannot be
// left on the deleted contact.
func TestContactMergeCoversEveryContactRelation(t *testing.T) {
	env := newAccountEnv(t)
	contacts, err := env.app.FindCollectionByNameOrId("contacts")
	if err != nil {
		t.Fatal(err)
	}
	cols, err := env.app.FindAllCollections()
	if err != nil {
		t.Fatal(err)
	}
	svc := ledger.NewService(env.app, env.access)
	ctx := context.Background()
	contact := func(name string) (*core.Record, int64) {
		res, err := svc.SaveContact(ctx, env.actor, env.company.Id, ledger.ContactInput{DisplayName: name, IsCustomer: true, Active: true})
		if err != nil {
			t.Fatal(err)
		}
		return contactByPublicID(t, env.app, env.company.Id, res.ID), res.ID
	}
	source, sourceID := contact("Source")
	target, targetID := contact("Target")
	source.Set("is_donor", true)
	source.Set("is_member", true)
	if err := env.app.Save(source); err != nil {
		t.Fatal(err)
	}
	// Rows go straight to SQL: only the reference matters here.
	if _, err := env.app.NonconcurrentDB().NewQuery("PRAGMA ignore_check_constraints = 1").Execute(); err != nil {
		t.Fatal(err)
	}
	type reference struct{ table, column, id string }
	var refs []reference
	for _, col := range cols {
		for _, field := range col.Fields {
			rel, ok := field.(*core.RelationField)
			if !ok || rel.CollectionId != contacts.Id {
				continue
			}
			id := strings.ToLower(strings.ReplaceAll(col.Name+rel.Name, "_", "") + "000000000000000")[:15]
			values := map[string]any{"id": id, "company": env.company.Id, rel.Name: source.Id}
			if col.Fields.GetByName("public_id") != nil {
				values["public_id"] = 5_000_000 + len(refs)
			}
			for _, unique := range []string{"invoice_no", "estimate_no", "order_no", "credit_memo_no", "pay_run"} {
				if col.Fields.GetByName(unique) != nil {
					values[unique] = id
				}
			}
			if _, err := env.app.NonconcurrentDB().Insert(col.Name, values).Execute(); err != nil {
				t.Fatalf("%s.%s: %v", col.Name, rel.Name, err)
			}
			refs = append(refs, reference{col.Name, rel.Name, id})
		}
	}
	if len(refs) < 20 {
		t.Fatalf("contact relations = %d", len(refs))
	}
	schedules, err := env.app.FindCollectionByNameOrId("recurring_documents")
	if err != nil {
		t.Fatal(err)
	}
	schedule := core.NewRecord(schedules)
	schedule.Load(map[string]any{
		"company": env.company.Id, "name": "Dues", "frequency": "annual", "day_anchor": "day_of_month", "start_date": "2026-01-01",
		"end_type": "never", "document_kind": "invoice", "automation_mode": "draft",
		"template": map[string]any{"contact_id": sourceID, "lines": []any{map[string]any{"account_id": sourceID}}},
	})
	if err := env.app.Save(schedule); err != nil {
		t.Fatal(err)
	}

	// Two memberships cannot collapse onto one contact.
	if _, err := env.app.NonconcurrentDB().Insert("members", map[string]any{"id": "targetmember000", "company": env.company.Id, "contact": target.Id, "public_id": 6_000_000}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, sourceID, targetID); !errors.Is(err, ledger.ErrInvalidContact) {
		t.Fatalf("merging two members = %v", err)
	}
	if _, err := env.app.NonconcurrentDB().NewQuery("DELETE FROM members WHERE id = 'targetmember000'").Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeContact(ctx, env.actor, env.company.Id, sourceID, targetID); err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		var got string
		if err := env.app.DB().NewQuery("SELECT " + ref.column + " FROM " + ref.table + " WHERE id = '" + ref.id + "'").Row(&got); err != nil {
			t.Fatal(err)
		}
		if got != target.Id {
			t.Errorf("%s.%s stayed on the merged contact", ref.table, ref.column)
		}
	}
	merged := contactByPublicID(t, env.app, env.company.Id, targetID)
	if !merged.GetBool("is_donor") || !merged.GetBool("is_member") {
		t.Error("the donor and member flags were lost")
	}
	schedule, err = env.app.FindRecordById("recurring_documents", schedule.Id)
	if err != nil {
		t.Fatal(err)
	}
	var template struct {
		Contact int64 `json:"contact_id"`
		Lines   []struct {
			Account int64 `json:"account_id"`
		} `json:"lines"`
	}
	if err := schedule.UnmarshalJSONField("template", &template); err != nil || template.Contact != targetID || len(template.Lines) != 1 || template.Lines[0].Account != sourceID {
		t.Errorf("template = %+v, %v", template, err)
	}
}
