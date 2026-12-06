package backup

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestMAUIChartPreviewKeepsExactTotalAndValidatesBeyondPreview(t *testing.T) {
	ctx := context.Background()
	accounts := make([]MAUIAccount, chartPreviewRows+2)
	for i := range accounts {
		accounts[i] = MAUIAccount{ID: uint32(len(accounts) - i), Name: "Example", TypeCode: 31}
	}
	preview, err := PreviewMAUIChart(ctx, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if preview.TotalRows != len(accounts) || len(preview.PreviewRows) != chartPreviewRows {
		t.Fatalf("got %d preview rows of %d total", len(preview.PreviewRows), preview.TotalRows)
	}
	if row := preview.PreviewRows[0]; row.TypeCode != 31 || row.NativeType != "" {
		t.Fatalf("unexpected type for unverified code 31: %+v", row)
	}

	// The chart is already sorted by the first preview call. These two rows
	// are beyond the display cap and still need hierarchy validation.
	penultimate, last := &accounts[len(accounts)-2], &accounts[len(accounts)-1]
	penultimate.ParentID, last.ParentID = uint16(last.ID), uint16(penultimate.ID)
	if _, err := PreviewMAUIChart(ctx, accounts); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("cycle beyond preview cap returned %v", err)
	}
}

func TestMAUIChartPreviewBoundsHierarchyAndReportText(t *testing.T) {
	ctx := context.Background()
	accounts := make([]MAUIAccount, chartPreviewRows)
	for i := range accounts {
		accounts[i] = MAUIAccount{ID: uint32(i + 1), Name: strings.Repeat("界", 150), TypeCode: 12}
		if i > 0 {
			accounts[i].ParentID = uint16(min(i, maxChartDepth-1))
		}
	}
	preview, err := PreviewMAUIChart(ctx, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if preview.TotalRows != len(accounts) || len(preview.PreviewRows) == 0 || len(preview.PreviewRows) >= chartPreviewRows {
		t.Fatalf("got %d preview rows of %d total", len(preview.PreviewRows), preview.TotalRows)
	}
	if row := preview.PreviewRows[1]; row.FullName != accounts[0].Name+":"+accounts[1].Name {
		t.Fatalf("full hierarchy was not preserved")
	}

	accounts[maxChartDepth].ParentID = maxChartDepth
	if _, err := PreviewMAUIChart(ctx, accounts); !errors.Is(err, ErrChartLimit) {
		t.Fatalf("hierarchy deeper than the limit returned %v", err)
	}
}
