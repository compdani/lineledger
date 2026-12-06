package apiv1

import (
	"net/url"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

type pagination struct {
	path    string
	query   url.Values
	page    int64
	perPage int64
	total   int64
}

func newPagination(e *core.RequestEvent) pagination {
	query := e.Request.URL.Query()
	page := queryInt(query, "page", 1)
	perPage := queryInt(query, "per_page", 25)
	// Use the operator-configured origin behind TLS-terminating proxies.
	// A client-controlled Host must never become a credential-bearing next link.
	path := url.URL{Path: e.Request.URL.Path}
	if configured, err := url.Parse(e.App.Settings().Meta.AppURL); err == nil && configured.Host != "" &&
		configured.User == nil && (configured.Scheme == "http" || configured.Scheme == "https") {
		path.Scheme, path.Host = configured.Scheme, configured.Host
	}
	// Keep the list parameters in links, as Laravel's withQueryString() does,
	// so following next_page_url stays on the same filtered list. Credential-
	// like or unrelated query parameters are ignored and never echoed.
	linkQuery := make(url.Values)
	for _, key := range []string{"search", "sort", "direction", "per_page", "status", "from", "to", "account_id", "bill_type"} {
		if values, ok := query[key]; ok {
			linkQuery[key] = values
		}
	}
	return pagination{path.String(), linkQuery, max(page, 1), min(max(perPage, 1), 100), 0}
}

func queryInt(query url.Values, key string, fallback int64) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(query.Get(key)), 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func (p pagination) lastPage() int64 {
	if p.total == 0 {
		return 1
	}
	return (p.total-1)/p.perPage + 1
}

func (p pagination) pageURL(page int64) *string {
	p.query.Set("page", strconv.FormatInt(page, 10))
	href := p.path + "?" + p.query.Encode()
	return &href
}

type pageLink struct {
	URL    *string `json:"url"`
	Label  string  `json:"label"`
	Page   *int64  `json:"page"`
	Active bool    `json:"active"`
}

type pageLinks struct {
	First *string `json:"first"`
	Last  *string `json:"last"`
	Prev  *string `json:"prev"`
	Next  *string `json:"next"`
}

type pageMeta struct {
	CurrentPage int64      `json:"current_page"`
	From        *int64     `json:"from"`
	LastPage    int64      `json:"last_page"`
	Links       []pageLink `json:"links"`
	Path        string     `json:"path"`
	PerPage     int64      `json:"per_page"`
	To          *int64     `json:"to"`
	Total       int64      `json:"total"`
}

func (p pagination) response(data any, count int) any {
	last := p.lastPage()
	links := pageLinks{First: p.pageURL(1), Last: p.pageURL(last)}
	prev, next := pageLink{Label: "&laquo; Previous"}, pageLink{Label: "Next &raquo;"}
	if p.page > 1 {
		n := p.page - 1
		links.Prev = p.pageURL(n)
		prev.Page, prev.URL = &n, links.Prev
	}
	if p.page < last {
		n := p.page + 1
		links.Next = p.pageURL(n)
		next.Page, next.URL = &n, links.Next
	}
	meta := pageMeta{CurrentPage: p.page, LastPage: last, Path: p.path, PerPage: p.perPage, Total: p.total}
	if count > 0 {
		from := (p.page-1)*p.perPage + 1
		to := from + int64(count) - 1
		meta.From, meta.To = &from, &to
	}
	meta.Links = append(meta.Links, prev)
	addPages := func(first, last int64) {
		for n := first; n <= last; n++ {
			meta.Links = append(meta.Links, pageLink{p.pageURL(n), strconv.FormatInt(n, 10), &n, p.page == n})
		}
	}
	gap := pageLink{Label: "..."}
	switch {
	case last < 14:
		addPages(1, last)
	case p.page <= 6:
		addPages(1, 8)
		meta.Links = append(meta.Links, gap)
		addPages(last-1, last)
	case p.page >= last-5:
		addPages(1, 2)
		meta.Links = append(meta.Links, gap)
		addPages(last-7, last)
	default:
		addPages(1, 2)
		meta.Links = append(meta.Links, gap)
		addPages(p.page-3, p.page+3)
		meta.Links = append(meta.Links, gap)
		addPages(last-1, last)
	}
	meta.Links = append(meta.Links, next)
	return struct {
		Data  any       `json:"data"`
		Links pageLinks `json:"links"`
		Meta  pageMeta  `json:"meta"`
	}{data, links, meta}
}
