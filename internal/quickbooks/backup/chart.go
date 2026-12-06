package backup

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	chartPreviewRows = 200
	// Leave room for JSON escaping and metadata in the protected job result.
	chartPreviewTextBytes = 256 << 10
	maxChartDepth         = 64
)

type ChartPreview struct {
	TotalRows   int               `json:"total_rows"`
	PreviewRows []ChartPreviewRow `json:"preview_rows"`
}

type ChartPreviewRow struct {
	Number     string `json:"number,omitempty"`
	FullName   string `json:"full_name"`
	NativeType string `json:"native_type,omitempty"`
	TypeCode   uint8  `json:"type_code"`
}

var mauiNativeTypes = [...]string{
	"BANK", "AR", "OCASSET", "FIXASSET", "OASSET", "AP", "CCARD", "OCLIAB",
	"LTLIAB", "EQUITY", "INC", "COGS", "EXP", "EXINC", "EXEXP", "NONPOSTING",
}

// ReadChartPreview validates the whole observed MAUI chart, then projects a
// bounded prefix in account ID order. It reports only native account fields.
func ReadChartPreview(ctx context.Context, src io.Reader, maxBytes int64) (ChartPreview, error) {
	accounts, err := ReadMAUIAccounts(ctx, src, maxBytes)
	if err != nil {
		return ChartPreview{}, err
	}
	return PreviewMAUIChart(ctx, accounts)
}

// PreviewMAUIChart validates the hierarchy and builds the bounded Setup summary.
func PreviewMAUIChart(ctx context.Context, accounts []MAUIAccount) (ChartPreview, error) {
	slices.SortFunc(accounts, func(a, b MAUIAccount) int { return cmp.Compare(a.ID, b.ID) })
	byID := make(map[uint32]int, len(accounts))
	for i, account := range accounts {
		byID[account.ID] = i
	}
	if err := validateMAUIHierarchy(ctx, accounts, byID); err != nil {
		return ChartPreview{}, err
	}

	preview := ChartPreview{
		TotalRows: len(accounts), PreviewRows: make([]ChartPreviewRow, 0, min(len(accounts), chartPreviewRows)),
	}
	textBytes := 0
	for _, account := range accounts[:min(len(accounts), chartPreviewRows)] {
		var names [maxChartDepth]string
		start := len(names) - 1
		names[start] = account.Name
		for parentID := account.ParentID; parentID != 0; {
			parent := accounts[byID[uint32(parentID)]]
			start--
			names[start] = parent.Name
			parentID = parent.ParentID
		}
		row := ChartPreviewRow{
			Number: account.Number, FullName: strings.Join(names[start:], ":"), TypeCode: account.TypeCode,
		}
		row.NativeType = account.NativeType()
		textBytes += len(row.FullName) + len(row.Number)
		if textBytes > chartPreviewTextBytes {
			break
		}
		preview.PreviewRows = append(preview.PreviewRows, row)
	}
	return preview, nil
}

// NativeType returns the verified QuickBooks type for the observed MAUI code.
func (a MAUIAccount) NativeType() string {
	if int(a.TypeCode) >= len(mauiNativeTypes) {
		return ""
	}
	return mauiNativeTypes[a.TypeCode]
}

func validateMAUIHierarchy(ctx context.Context, accounts []MAUIAccount, byID map[uint32]int) error {
	// Zero denotes an unseen account, -1 a node in the current chain, and a
	// positive value a validated depth. Each node is visited at most twice.
	depths := make([]int, len(accounts))
	chain := make([]int, 0, maxChartDepth)
	for i := range accounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		chain = chain[:0]
		current := i
		for current >= 0 && depths[current] == 0 {
			depths[current] = -1
			chain = append(chain, current)
			parentID := accounts[current].ParentID
			if parentID == 0 {
				current = -1
				break
			}
			var exists bool
			current, exists = byID[uint32(parentID)]
			if !exists {
				return fmt.Errorf("missing MAUI account parent: %w", ErrCorrupt)
			}
		}
		depth := 0
		if current >= 0 {
			depth = depths[current]
			if depth == -1 {
				return fmt.Errorf("cyclic MAUI account hierarchy: %w", ErrCorrupt)
			}
		}
		if depth+len(chain) > maxChartDepth {
			return ErrChartLimit
		}
		for j := len(chain) - 1; j >= 0; j-- {
			depth++
			depths[chain[j]] = depth
		}
	}
	return nil
}
