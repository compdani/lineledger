package insights

import (
	"fmt"
	"hash/crc32"
	"sort"
	"time"
)

// RecentInsight is the storage projection the selector needs.
type RecentInsight struct {
	Type        string `db:"type"`
	InsightDate string `db:"insight_date"`
	Headline    string `db:"headline"`
}

// Rank mirrors App\Services\Insights\InsightSelector::rank:
//  1. anti-repeat (a key shown within its category window is suppressed unless
//     urgent);
//  2. variety (yesterday's category loses 10 points);
//  3. deterministic per-week jitter keyed on company + key;
//  4. score desc, category priority desc, key asc.
func Rank(candidates []Candidate, recent []RecentInsight, yesterdayCategory *Category, companyID string, today time.Time) []Candidate {
	lastShown := map[string]string{}
	for _, row := range recent {
		if _, seen := lastShown[row.Type]; !seen {
			lastShown[row.Type] = row.InsightDate
		}
	}

	eligible := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		last, seen := lastShown[candidate.Key]
		if !seen || candidate.Urgent {
			eligible = append(eligible, candidate)
			continue
		}
		parsed, err := time.Parse(time.DateOnly, last)
		if err != nil {
			eligible = append(eligible, candidate)
			continue
		}
		daysSince := int(today.Sub(parsed).Hours() / 24)
		if daysSince >= candidate.Category.AntiRepeatDays() {
			eligible = append(eligible, candidate)
		}
	}

	type scored struct {
		candidate Candidate
		score     int
	}
	pairs := make([]scored, 0, len(eligible))
	isoYear, isoWeek := today.ISOWeek()
	for _, candidate := range eligible {
		score := candidate.Score
		if yesterdayCategory != nil && candidate.Category == *yesterdayCategory {
			score -= 10
		}
		sum := crc32.ChecksumIEEE([]byte(fmt.Sprintf("%s:%s:%04d-%02d", companyID, candidate.Key, isoYear, isoWeek)))
		score += int(sum % 7)
		pairs = append(pairs, scored{candidate: candidate, score: score})
	}

	sort.Slice(pairs, func(i, j int) bool {
		left, right := pairs[i], pairs[j]
		if left.score != right.score {
			return left.score > right.score
		}
		if left.candidate.Category.Priority() != right.candidate.Category.Priority() {
			return left.candidate.Category.Priority() > right.candidate.Category.Priority()
		}
		return left.candidate.Key < right.candidate.Key
	})

	out := make([]Candidate, len(pairs))
	for index, pair := range pairs {
		out[index] = pair.candidate
	}
	return out
}
