package audit_test

import (
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/audit"
)

func TestExternalCheckpointDetectsSuffixRollback(t *testing.T) {
	app := newMigratedApp(t)
	company := createSyntheticCompany(t, app, "Checkpoint Company", "checkpoint")
	appendInTx(t, app, audit.Event{CompanyID: company.Id, Action: "created"})
	appendInTx(t, app, audit.Event{CompanyID: company.Id, Action: "posted"})
	report, err := audit.VerifySnapshot(app, company.Id, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := audit.NewCheckpoint(report)
	if err != nil {
		t.Fatal(err)
	}
	appendInTx(t, app, audit.Event{CompanyID: company.Id, Action: "updated"})
	report, err = audit.VerifySnapshot(app, company.Id, &checkpoint)
	if err != nil || !report.OK || report.LastSequence != 3 {
		t.Fatalf("extended chain: %+v, %v", report, err)
	}
	if _, err := audit.VerifySnapshot(app, "different", &checkpoint); err == nil {
		t.Fatal("accepted a different company's checkpoint")
	}
	dropTriggersForOfflineTamperTest(t, app)
	if _, err := app.DB().NewQuery("DELETE FROM ll_audit_rows WHERE company = {:company} AND sequence >= 2").
		Bind(dbx.Params{"company": company.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	report, err = audit.VerifySnapshot(app, company.Id, nil)
	if err != nil || !report.OK {
		t.Fatalf("remaining prefix: %+v, %v", report, err)
	}
	report, err = audit.VerifySnapshot(app, company.Id, &checkpoint)
	if err != nil || report.OK || !hasIssue(report, audit.IssueCheckpointMismatch, "") {
		t.Fatalf("rolled-back chain: %+v, %v", report, err)
	}
}
