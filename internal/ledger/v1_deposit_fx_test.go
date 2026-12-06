package ledger

import "testing"

func TestDepositHomeCentsMatchesHalfAwayFromZero(t *testing.T) {
	cases := []struct {
		foreign int64
		rate    string
		want    int64
	}{
		{100_000, "1.35", 135_000},
		{100_000, "1.40", 140_000},
		{100, "1.005", 101},
		{-100_000, "1.35", -135_000},
		{-100, "1.005", -101},
		{0, "1.35", 0},
		{987_654, "1", 987_654},
	}
	for _, tc := range cases {
		got, err := depositHomeCents(tc.foreign, tc.rate)
		if err != nil {
			t.Fatalf("depositHomeCents(%d, %s): %v", tc.foreign, tc.rate, err)
		}
		if got != tc.want {
			t.Fatalf("depositHomeCents(%d, %s) = %d, want %d", tc.foreign, tc.rate, got, tc.want)
		}
	}
}

func TestApplyDepositRoundingPlugNudgesLargestLeg(t *testing.T) {
	homes := []int64{101, 101}
	applyDepositRoundingPlug(homes, 201)
	if homes[0] != 100 || homes[1] != 101 {
		t.Fatalf("equal legs = %v, want the earliest leg to absorb the cent", homes)
	}

	larger := []int64{50, 151}
	applyDepositRoundingPlug(larger, 200)
	if larger[0] != 50 || larger[1] != 150 {
		t.Fatalf("largest leg = %v, want the second leg reduced", larger)
	}

	negative := []int64{14_000, -21_000}
	applyDepositRoundingPlug(negative, -7_000)
	if negative[0] != 14_000 || negative[1] != -21_000 {
		t.Fatalf("already balanced signed legs = %v", negative)
	}
}
