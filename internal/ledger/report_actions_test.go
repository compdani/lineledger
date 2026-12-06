package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestReportActionsAuthorizeBeforeLookingUpData(t *testing.T) {
	env := newAccountEnv(t)
	ctx := context.Background()
	svc := ledger.NewService(env.app, env.access)
	if _, err := svc.AssignUnattributedAR(ctx, env.salesActor, env.company.Id, 1, []int64{1}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("assign without Reports access = %v", err)
	}
	if _, err := svc.RecognizeDeferredContribution(ctx, env.salesActor, env.company.Id, ledger.DeferredContributionInput{}); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("recognize without Reports access = %v", err)
	}
	if _, err := svc.AssignUnattributedAR(ctx, env.otherActor, env.company.Id, 1, []int64{1}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("foreign assignment = %v", err)
	}
	if _, err := svc.RecognizeDeferredContribution(ctx, env.otherActor, env.company.Id, ledger.DeferredContributionInput{}); !errors.Is(err, access.ErrAccessDenied) {
		t.Fatalf("foreign recognition = %v", err)
	}
	if _, err := svc.AssignUnattributedAR(ctx, env.salesActor, env.company.Id, 1, nil); !errors.Is(err, access.ErrSectionForbidden) {
		t.Fatalf("assign with no lines without Reports access = %v", err)
	}
	key, err := access.NewAPIKeyPrincipal(env.app, "report-actions-key", env.company.Id, []string{"reports:read"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := access.NewIntegrationPrincipal(env.app, "report-actions-app", env.company.Id, []string{"reports:read"})
	if err != nil {
		t.Fatal(err)
	}
	for name, actor := range map[string]*access.Principal{"API key": key, "AI app": app} {
		if _, err := svc.AssignUnattributedAR(ctx, actor, env.company.Id, 1, []int64{1}); !errors.Is(err, access.ErrAudienceForbidden) {
			t.Fatalf("%s assignment = %v", name, err)
		}
		if _, err := svc.RecognizeDeferredContribution(ctx, actor, env.company.Id, ledger.DeferredContributionInput{}); !errors.Is(err, access.ErrAudienceForbidden) {
			t.Fatalf("%s recognition = %v", name, err)
		}
	}
}
