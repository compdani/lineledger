package web

import (
	"net/url"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/search"
)

// listPage is one Laravel-style paginate() window. Laravel's staff lists use
// 25 rows per page; per_page is accepted up to 100 so existing API callers can
// still request a larger slice without falling back to a silent 100-row cap.
type listPage struct {
	Page    int
	PerPage int
	Limit   int
	Offset  int
}

func parseListPage(query url.Values) listPage {
	page := 1
	if value, err := strconv.Atoi(strings.TrimSpace(query.Get("page"))); err == nil && value > 0 {
		page = value
	}
	perPage := 25
	if value, err := strconv.Atoi(strings.TrimSpace(query.Get("per_page"))); err == nil && value > 0 {
		perPage = value
	}
	if perPage > 100 {
		perPage = 100
	}
	if page > 1_000_000 {
		page = 1_000_000
	}
	return listPage{Page: page, PerPage: perPage, Limit: perPage, Offset: (page - 1) * perPage}
}

func paginationMeta(page listPage, total int64) map[string]any {
	totalPages := 0
	if total > 0 {
		totalPages = int((total + int64(page.PerPage) - 1) / int64(page.PerPage))
	}
	return map[string]any{
		"page": page.Page, "per_page": page.PerPage, "total": total, "total_pages": totalPages,
	}
}

// parseListSort maps a queried sort key to a safe column and direction. An
// unknown field or direction falls back to the Laravel default instead of
// reaching the query builder.
func parseListSort(query url.Values, allowed map[string]string, defaultField, defaultDir string) string {
	field := allowed[strings.TrimSpace(query.Get("sort"))]
	if field == "" {
		field = defaultField
	}
	dir := strings.ToLower(strings.TrimSpace(query.Get("dir")))
	if dir == "" {
		dir = strings.TrimSpace(query.Get("direction"))
	}
	if dir != "asc" && dir != "desc" {
		dir = defaultDir
	}
	if dir == "desc" {
		return "-" + field
	}
	return field
}

// Include only live contacts of the same tenant when searching by name.
const listContactNameFilter = "contact.company = {:company} && contact.deleted_at = '' && contact.display_name ~ {:search}"

// countRecordsByFilter counts the same records as FindRecordsByFilter,
// including its joins when the search references a related record.
func countRecordsByFilter(app core.App, collection string, filter string, params dbx.Params) (int64, error) {
	col, err := app.FindCachedCollectionByNameOrId(collection)
	if err != nil {
		return 0, err
	}
	resolver := core.NewRecordFieldResolver(app, col, nil, true)
	expr, err := search.FilterData(filter).BuildExpr(resolver, params)
	if err != nil {
		return 0, err
	}
	table := app.DB().QuoteSimpleColumnName(col.Name)
	query := app.RecordQuery(col).Select("COUNT(DISTINCT " + table + ".id)").AndWhere(expr)
	if err := resolver.UpdateQuery(query); err != nil {
		return 0, err
	}
	var total int64
	err = query.Row(&total)
	return total, err
}
