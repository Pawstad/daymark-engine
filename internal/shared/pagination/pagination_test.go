package pagination

import "testing"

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

func TestNewMeta_CalculatesTotalPages(t *testing.T) {
	cases := []struct {
		name           string
		page           int
		perPage        int
		total          int64
		wantTotalPages int64
	}{
		{"zero total", 1, 20, 0, 0},
		{"exact multiple", 2, 20, 40, 2},
		{"remainder rounds up", 2, 20, 45, 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMeta(Normalize(tc.page, tc.perPage), tc.total)
			if m.TotalPages != tc.wantTotalPages || m.Page != tc.page || m.PerPage != tc.perPage || m.Total != tc.total {
				t.Fatalf("unexpected meta: %+v", m)
			}
		})
	}
}
