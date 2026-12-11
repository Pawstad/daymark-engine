package pagination

const (
	DefaultPage    = 1
	MaxPage        = 10_000
	DefaultPerPage = 20
	MaxPerPage     = 100
)

type Params struct {
	Page    int
	PerPage int
}

func Normalize(page, perPage int) Params {
	if page < 1 {
		page = DefaultPage
	}
	if page > MaxPage {
		page = MaxPage
	}
	if perPage < 1 {
		perPage = DefaultPerPage
	}
	if perPage > MaxPerPage {
		perPage = MaxPerPage
	}
	return Params{Page: page, PerPage: perPage}
}

func (p Params) Offset() int {
	n := Normalize(p.Page, p.PerPage)
	return (n.Page - 1) * n.PerPage
}

type Meta struct {
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	Total      int64 `json:"total"`
	TotalPages int64 `json:"total_pages"`
}

func NewMeta(p Params, total int64) Meta {
	n := Normalize(p.Page, p.PerPage)
	if total < 0 {
		total = 0
	}

	var totalPages int64
	if total > 0 {
		// Overflow-safe ceil(total / PerPage)
		totalPages = (total-1)/int64(n.PerPage) + 1
	}

	return Meta{
		Page:       n.Page,
		PerPage:    n.PerPage,
		Total:      total,
		TotalPages: totalPages,
	}
}
