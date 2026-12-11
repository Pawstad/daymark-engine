package pagination

import (
	"math"
	"testing"
)

func TestNormalize_ClampsBounds(t *testing.T) {
	cases := []struct {
		name        string
		page        int
		perPage     int
		wantPage    int
		wantPerPage int
		wantOffset  int
	}{
		{"negative page and oversized limit", -1, 500, DefaultPage, MaxPerPage, 0},
		{"zero values use defaults", 0, 0, DefaultPage, DefaultPerPage, 0},
		{"page 3 offset", 3, 25, 3, 25, 50},
		{"huge page clamped to MaxPage", math.MaxInt, 100, MaxPage, MaxPerPage, (MaxPage - 1) * MaxPerPage},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Normalize(tc.page, tc.perPage)
			if p.Page != tc.wantPage || p.PerPage != tc.wantPerPage || p.Offset() != tc.wantOffset {
				t.Fatalf("got %+v (offset=%d), want page=%d perPage=%d offset=%d",
					p, p.Offset(), tc.wantPage, tc.wantPerPage, tc.wantOffset)
			}
		})
	}
}

func TestNewMeta_CalculatesTotalPagesAndGuardsEdgeCases(t *testing.T) {
	cases := []struct {
		name           string
		params         Params
		total          int64
		wantPage       int
		wantPerPage    int
		wantTotal      int64
		wantTotalPages int64
	}{
		{"zero total", Normalize(1, 20), 0, 1, 20, 0, 0},
		{"negative total clamped to zero", Normalize(1, 20), -50, 1, 20, 0, 0},
		{"exact multiple", Normalize(2, 20), 40, 2, 20, 40, 2},
		{"remainder rounds up", Normalize(2, 20), 45, 2, 20, 45, 3},
		{"unnormalized zero PerPage does not divide by zero", Params{Page: 0, PerPage: 0}, 25, DefaultPage, DefaultPerPage, 25, 2},
		{"MaxInt64 total does not overflow", Normalize(1, 20), math.MaxInt64, 1, 20, math.MaxInt64, (math.MaxInt64-1)/20 + 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMeta(tc.params, tc.total)
			if m.TotalPages != tc.wantTotalPages || m.Page != tc.wantPage || m.PerPage != tc.wantPerPage || m.Total != tc.wantTotal {
				t.Fatalf("unexpected meta: got %+v, want page=%d perPage=%d total=%d totalPages=%d",
					m, tc.wantPage, tc.wantPerPage, tc.wantTotal, tc.wantTotalPages)
			}
		})
	}
}

func TestOffset_UnnormalizedParamsNeverNegative(t *testing.T) {
	if got := (Params{Page: 0, PerPage: 20}).Offset(); got != 0 {
		t.Fatalf("expected offset 0 for unnormalized page 0, got %d", got)
	}
}
