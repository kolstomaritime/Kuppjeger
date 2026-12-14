package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Market is one part of FINN that Kuppjeger can search.
type Market struct {
	Key  string
	Name string
	Path string
}

var Markets = []Market{
	{"torget", "Torget (general items)", "/recommerce/forsale/search"},
	{"car", "Cars", "/mobility/search/car"},
	{"boat", "Boats", "/mobility/search/boat"},
	{"mc", "MC", "/mobility/search/mc"},
	{"caravan", "Caravans and motorhomes", "/mobility/search/caravan"},
}

func marketByKey(k string) Market {
	for _, m := range Markets {
		if m.Key == k {
			return m
		}
	}
	return Markets[0]
}

// FilterItem is one choice in a list filter; it can have sub-choices
// (brand → model → variant, county → municipality, category → subcategory).
type FilterItem struct {
	Display  string       `json:"display_name"`
	Name     string       `json:"name"`
	Value    string       `json:"value"`
	Hits     int          `json:"hits"`
	Selected bool         `json:"selected"`
	Items    []FilterItem `json:"filter_items"`
}

// Filter is one of FINN's search filters for a market.
type Filter struct {
	Display  string       `json:"display_name"`
	Name     string       `json:"name"`
	Type     string       `json:"type"`
	Items    []FilterItem `json:"filter_items"`
	Min      float64      `json:"min_value"`
	Max      float64      `json:"max_value"`
	Step     float64      `json:"step"`
	Unit     string       `json:"unit"`
	NameFrom string       `json:"name_from"`
	NameTo   string       `json:"name_to"`
	IsYear   bool         `json:"is_year"`
}

func (f Filter) IsRange() bool { return f.Type == "RANGE_FILTER" && f.NameFrom != "" }
func (f Filter) IsList() bool  { return f.Type == "STANDARD_FILTER" && len(f.Items) > 0 }

// SearchInfo is what FINN tells about a search: how many hits and which filters apply.
type SearchInfo struct {
	Total   int
	Filters []Filter
}

// findSearchObject finds the decoded object holding "filters" and "metadata".
func findSearchObject(v any, depth int) map[string]any {
	if depth > 14 {
		return nil
	}
	switch t := v.(type) {
	case map[string]any:
		if _, ok := t["filters"].([]any); ok {
			if _, ok := t["metadata"].(map[string]any); ok {
				return t
			}
		}
		for _, c := range t {
			if r := findSearchObject(c, depth+1); r != nil {
				return r
			}
		}
	case []any:
		for _, c := range t {
			if r := findSearchObject(c, depth+1); r != nil {
				return r
			}
		}
	}
	return nil
}

func parseSearchInfo(html string) (*SearchInfo, error) {
	for _, b := range scriptJSON.FindAllStringSubmatch(html, -1) {
		v := decodeBlock(b[1])
		if v == nil {
			continue
		}
		obj := findSearchObject(v, 0)
		if obj == nil {
			continue
		}
		info := &SearchInfo{}
		raw, _ := json.Marshal(obj["filters"])
		var fs []Filter
		if err := json.Unmarshal(raw, &fs); err != nil {
			return nil, err
		}
		for _, f := range fs {
			if f.IsRange() || f.IsList() {
				info.Filters = append(info.Filters, f)
			}
		}
		if md, ok := obj["metadata"].(map[string]any); ok {
			if rs, ok := md["result_size"].(map[string]any); ok {
				if n, ok := rs["match_count"].(float64); ok {
					info.Total = int(n)
				}
			}
		}
		return info, nil
	}
	return nil, errors.New("FINN did not return filter information for this search")
}

// FetchSearchInfo reads the first page of a search to get its filters and hit count.
func FetchSearchInfo(u string) (*SearchInfo, error) {
	html, err := fetchPage(u)
	if err != nil {
		return nil, err
	}
	return parseSearchInfo(html)
}

// Query is a search being built: a market plus FINN's own URL parameters.
type Query struct {
	Market Market
	Values url.Values
}

// ignoredParams are not search criteria.
var ignoredParams = map[string]bool{"page": true, "sort": true, "lat": true, "lon": true, "zoom": true}

func ParseQuery(raw string) (Query, error) {
	n, err := NormalizeSearchURL(raw)
	if err != nil {
		return Query{}, err
	}
	u, _ := url.Parse(n)
	q := Query{Values: url.Values{}}
	found := false
	for _, m := range Markets {
		if strings.TrimRight(u.Path, "/") == m.Path {
			q.Market, found = m, true
		}
	}
	if !found {
		q.Market = Market{Key: "other", Name: "Other FINN search", Path: u.Path}
	}
	for k, vs := range u.Query() {
		if ignoredParams[k] {
			continue
		}
		for _, v := range vs {
			if strings.TrimSpace(v) != "" {
				q.Values.Add(k, v)
			}
		}
	}
	return q, nil
}

// URL builds the FINN search address (newest listings first).
func (q Query) URL() string {
	v := url.Values{}
	for k, vs := range q.Values {
		for _, x := range vs {
			if strings.TrimSpace(x) != "" {
				v.Add(k, x)
			}
		}
	}
	v.Set("sort", "PUBLISHED_DESC")
	return "https://www.finn.no" + q.Market.Path + "?" + v.Encode()
}

func (q Query) Clone() Query {
	v := url.Values{}
	for k, vs := range q.Values {
		v[k] = append([]string(nil), vs...)
	}
	return Query{Market: q.Market, Values: v}
}

func (q Query) Has(name, value string) bool {
	for _, x := range q.Values[name] {
		if x == value {
			return true
		}
	}
	return false
}

func (q Query) Toggle(name, value string, on bool) {
	var keep []string
	for _, x := range q.Values[name] {
		if x != value {
			keep = append(keep, x)
		}
	}
	if on {
		keep = append(keep, value)
	}
	if len(keep) == 0 {
		delete(q.Values, name)
	} else {
		q.Values[name] = keep
	}
}

// paramNames lists every URL parameter a list filter can use (sub-items may use other names,
// e.g. category → sub_category → product_category).
func (f Filter) paramNames() map[string]bool {
	names := map[string]bool{f.Name: true}
	var walk func([]FilterItem)
	walk = func(items []FilterItem) {
		for _, it := range items {
			if it.Name != "" {
				names[it.Name] = true
			}
			walk(it.Items)
		}
	}
	walk(f.Items)
	if f.IsRange() {
		names = map[string]bool{f.NameFrom: true, f.NameTo: true}
	}
	return names
}

// Clear removes all choices for a filter.
func (q Query) Clear(f Filter) {
	for n := range f.paramNames() {
		delete(q.Values, n)
	}
}

// Summary describes what is chosen for a filter, e.g. "Volvo, Toyota" or "2015 – 2020".
func (q Query) Summary(f Filter) string {
	if f.IsRange() {
		from, to := q.Values.Get(f.NameFrom), q.Values.Get(f.NameTo)
		if from == "" && to == "" {
			return ""
		}
		unit := ""
		if f.Unit != "" {
			unit = " " + f.Unit
		}
		switch {
		case from != "" && to != "":
			return fmt.Sprintf("%s – %s%s", groupDigits(from, f.IsYear), groupDigits(to, f.IsYear), unit)
		case from != "":
			return fmt.Sprintf("from %s%s", groupDigits(from, f.IsYear), unit)
		default:
			return fmt.Sprintf("up to %s%s", groupDigits(to, f.IsYear), unit)
		}
	}
	var names []string
	var walk func([]FilterItem)
	walk = func(items []FilterItem) {
		for _, it := range items {
			name := it.Name
			if name == "" {
				name = f.Name
			}
			if q.Has(name, it.Value) {
				names = append(names, it.Display)
			}
			walk(it.Items)
		}
	}
	walk(f.Items)
	// choices FINN no longer lists (e.g. no current hits) still count
	known := len(names)
	total := 0
	for n := range f.paramNames() {
		total += len(q.Values[n])
	}
	if total > known {
		names = append(names, fmt.Sprintf("+%d more", total-known))
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), len(names)-3)
	}
	return strings.Join(names, ", ")
}

func groupDigits(s string, isYear bool) string {
	if isYear {
		return s
	}
	var n int64
	if _, err := fmt.Sscan(s, &n); err != nil {
		return s
	}
	return strings.TrimSuffix(kr(float64(n)), " kr")
}

// Describe gives a short human summary of a whole query, used as a default name.
func (q Query) Describe(filters []Filter) string {
	var parts []string
	if kw := q.Values.Get("q"); kw != "" {
		parts = append(parts, kw)
	}
	for _, f := range filters {
		if f.Name == "location" || f.Name == "published" {
			continue
		}
		if s := q.Summary(f); s != "" && !strings.Contains(s, "more") {
			parts = append(parts, s)
		}
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) == 0 {
		return q.Market.Name
	}
	return strings.Join(parts, ", ")
}

// SortedKeys returns the parameter names in a stable order (for tests and display).
func (q Query) SortedKeys() []string {
	var ks []string
	for k := range q.Values {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
