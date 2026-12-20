package devfhir

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Query describes a local search or an upstream FHIR type search URL.
// Fixed parameters override caller values. Rename maps public names to search keys.
type Query struct {
	Type     string            `json:"type"`
	Endpoint string            `json:"endpoint,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	Rename   map[string]string `json:"rename,omitempty"`
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, typ, base string) {
	if err := r.ParseForm(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.Method == "POST" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		fail(w, 400, "Use form-encoded search parameters")
		return
	}
	q := r.Form
	var handler Handler
	if names, ok := q["_query"]; ok {
		if len(names) != 1 || names[0] == "" {
			fail(w, 400, "Expected one query name")
			return
		}
		name := names[0]
		handler = s.Queries[name]
		if handler == nil {
			q.Del("_query")
			cfg, found := s.ConfiguredQueries[name]
			if !found || cfg.Type != typ {
				fail(w, 400, "Unknown named query for "+typ)
				return
			}
			params := url.Values{}
			for k, vals := range q {
				if to := cfg.Rename[k]; to != "" {
					k = to
				}
				params[k] = append(params[k], vals...)
			}
			for k, val := range cfg.Params {
				params.Set(k, val)
			}
			q = params
			if cfg.Endpoint != "" {
				s.proxy(w, r, cfg.Endpoint, q)
				return
			}
		}
	}
	var includes []include
	for k, vals := range q {
		switch k {
		case "_include", "_revinclude":
			for _, value := range vals {
				src, field, _ := strings.Cut(value, ":")
				spec := s.catalog.parameter(src, field)
				if s.catalog.resources[src] == nil || spec == nil || spec[0] != "reference" || k == "_include" && src != typ {
					fail(w, 400, "Invalid inclusion "+value)
					return
				}
				includes = append(includes, include{src, spec, k == "_revinclude"})
			}
			continue
		case "_count", "_offset", "_sort", "_summary", "_format", "_pretty", "_total":
			continue
		}
		if handler == nil {
			if err := s.catalog.validateFilter(typ, k, vals); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	}
	count, offset := 100, 0
	for key, dst := range map[string]*int{"_count": &count, "_offset": &offset} {
		if q.Has(key) {
			n, err := strconv.Atoi(q.Get(key))
			if err != nil || n < 0 {
				fail(w, 400, "Invalid "+key)
				return
			}
			*dst = n
		}
	}
	if summary := q.Get("_summary"); summary != "" && summary != "false" && summary != "count" {
		fail(w, 400, "Only _summary=count or false supported")
		return
	}
	tx := s.db.Txn(false)
	defer tx.Abort()
	db := &DB{tx: tx, catalog: s.catalog}
	var matches []Resource
	if handler == nil {
		matches = db.find(typ, q)
	} else {
		params := url.Values{}
		for k, vals := range q {
			if k != "_query" {
				params[k] = append([]string(nil), vals...)
			}
		}
		results, err := handler(r.Context(), db, typ, params)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		for _, b := range results {
			id, _ := b["id"].(string)
			if b["resourceType"] != typ || !validID.MatchString(id) || id == "." || id == ".." {
				fail(w, 500, "Named query returned an invalid "+typ+" resource")
				return
			}
		}
		matches = append([]Resource(nil), results...)
	}
	if order := q.Get("_sort"); order != "" {
		code := strings.TrimPrefix(order, "-")
		spec := s.catalog.parameter(typ, code)
		if spec == nil {
			fail(w, 400, "Unknown sort parameter")
			return
		}
		sort.SliceStable(matches, func(i, j int) bool {
			if order[0] == '-' {
				i, j = j, i
			}
			return sortKey(matches[i], spec) < sortKey(matches[j], spec)
		})
	}
	total := len(matches)
	bundle := Resource{"resourceType": "Bundle", "type": "searchset", "total": total}
	links := []Resource{{"relation": "self", "url": base + "?" + q.Encode()}}
	if count > 0 && q.Get("_summary") != "count" {
		start := min(offset, total)
		end := start + min(count, total-start)
		var entries []Resource
		for _, b := range matches[start:end] {
			entries = append(entries, Resource{"fullUrl": base + "/" + b["id"].(string), "resource": b, "search": Resource{"mode": "match"}})
		}
		if len(includes) > 0 {
			entries = expand(tx, strings.TrimSuffix(base, typ), entries, includes)
		}
		if len(entries) > 0 {
			bundle["entry"] = entries
		}
		if end < total {
			q.Set("_offset", strconv.Itoa(end))
			links = append(links, Resource{"relation": "next", "url": base + "?" + q.Encode()})
		}
	}
	bundle["link"] = links
	send(w, 200, bundle)
}

func (s *Server) proxy(w http.ResponseWriter, r *http.Request, endpoint string, q url.Values) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		fail(w, 502, "Invalid configured endpoint")
		return
	}
	for k, vals := range u.Query() {
		q[k] = vals
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(r.Context(), "GET", u.String(), nil)
	if err != nil {
		fail(w, 502, "Invalid search request")
		return
	}
	req.Header.Set("Accept", "application/fhir+json")
	resp, err := s.Client.Do(req)
	if err != nil {
		fail(w, 502, "Upstream search failed")
		return
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if err != nil || len(data) > 16<<20 || !json.Valid(data) || resp.StatusCode >= 300 && resp.StatusCode < 400 {
		fail(w, 502, "Invalid upstream response")
		return
	}
	send(w, resp.StatusCode, json.RawMessage(data))
}

var common = map[string][]string{"_id": {"token", "id"}, "_lastUpdated": {"date", "meta.lastUpdated"}, "_tag": {"token", "meta.tag"}, "_security": {"token", "meta.security"}, "_profile": {"uri", "meta.profile"}, "_source": {"uri", "meta.source"}, "_language": {"token", "language"}}

func (c *catalog) parameter(typ, code string) []string {
	if spec := common[code]; spec != nil {
		return spec
	}
	return c.resources[typ][code]
}
func modifier(kind, mod string) bool {
	switch mod {
	case "", "missing":
		return true
	case "exact", "contains":
		return kind == "string"
	case "not", "text":
		return kind == "token"
	case "identifier":
		return kind == "reference"
	}
	return false
}
func (c *catalog) matchesAll(typ string, b Resource, q url.Values) bool {
	for key, terms := range q {
		code, mod, _ := strings.Cut(key, ":")
		spec := c.parameter(typ, code)
		if spec == nil {
			continue
		}
		values := fields(b, spec)
		for _, term := range terms {
			if mod == "missing" {
				if (len(values) == 0) != (term == "true") {
					return false
				}
				continue
			}
			hit := false
			for _, value := range values {
				for _, part := range strings.Split(term, ",") {
					if match(spec[0], code, mod, value, part) {
						hit = true
						break
					}
				}
				if hit {
					break
				}
			}
			if hit == (mod == "not") {
				return false
			}
		}
	}
	return true
}
func fields(b Resource, spec []string) []any {
	var out []any
	for _, path := range spec[1:] {
		out = walk(out, b, strings.Split(path, "."))
	}
	return out
}
func walk(out []any, x any, path []string) []any {
	if a, ok := x.([]any); ok {
		for _, el := range a {
			out = walk(out, el, path)
		}
		return out
	}
	if x == nil {
		return out
	}
	if len(path) == 0 {
		return append(out, x)
	}
	m, _ := x.(Resource)
	key := path[0]
	if y, ok := m[key]; ok {
		return walk(out, y, path[1:])
	}
	// Older releases often use an unsuffixed choice element in FHIRPath.
	switch key {
	case "effective", "value", "onset", "abatement", "occurrence", "performed", "deceased", "multipleBirth", "medication", "asNeeded", "timing", "reason", "reported", "subject", "author", "source", "target", "detail", "product", "serviced", "diagnosis", "procedure", "location", "dose", "rate", "quantity", "scheduled", "collected", "event", "when", "bounds", "item", "answer", "result", "expiration", "born", "age", "characteristic":
	default:
		return out
	}
	for k, y := range m {
		if strings.HasPrefix(k, key) && len(k) > len(key) && k[len(key)] >= 'A' && k[len(key)] <= 'Z' {
			out = walk(out, y, path[1:])
		}
	}
	return out
}
func sortKey(b Resource, spec []string) string {
	a := fields(b, spec)
	if len(a) == 0 {
		return ""
	}
	if m, ok := a[0].(Resource); ok {
		for _, key := range []string{"family", "start", "value", "code", "reference"} {
			if val := m[key]; val != nil {
				return fmt.Sprint(val)
			}
		}
	}
	return fmt.Sprint(a[0])
}
func str(x any) string {
	if x == nil {
		return ""
	}
	return fmt.Sprint(x)
}
func match(kind, code, mod string, x any, want string) bool {
	m, _ := x.(Resource)
	switch kind {
	case "string":
		if m != nil {
			for _, key := range []string{"text", "family", "given", "prefix", "suffix", "line", "city", "district", "state", "postalCode", "country", "display", "value"} {
				for _, item := range walk(nil, m[key], nil) {
					if match(kind, code, mod, item, want) {
						return true
					}
				}
			}
			return false
		}
		if mod == "exact" {
			return str(x) == want
		}
		a, b := strings.ToLower(str(x)), strings.ToLower(want)
		if mod == "contains" {
			return strings.Contains(a, b)
		}
		return strings.HasPrefix(a, b)
	case "token":
		if (code == "email" || code == "phone") && m["system"] != code {
			return false
		}
		if mod == "text" {
			for _, key := range []string{"text", "display"} {
				if m[key] != nil && match("string", code, "", m[key], want) {
					return true
				}
			}
		}
		if items, ok := m["coding"].([]any); ok {
			for _, item := range items {
				if match(kind, code, mod, item, want) {
					return true
				}
			}
			return false
		}
		if mod == "text" {
			return false
		}
		val := str(x)
		if m != nil {
			val = str(m["code"])
			if val == "" {
				val = str(m["value"])
			}
		}
		sys, c, pipe := strings.Cut(want, "|")
		if pipe {
			return sys == str(m["system"]) && (c == "" || c == val)
		}
		return val == want
	case "reference":
		if mod == "identifier" {
			return m["identifier"] != nil && match("token", code, "", m["identifier"], want)
		}
		ref := str(m["reference"])
		if m == nil {
			ref = str(x)
		}
		ref, _, _ = strings.Cut(ref, "/_history/")
		if code == "patient" && !strings.Contains("/"+ref, "/Patient/") {
			return false
		}
		return ref == want || strings.HasSuffix(ref, "/"+want)
	case "date", "number", "quantity":
		op, val := prefix(want)
		if kind == "date" {
			lo, hi := str(x), str(x)
			if m != nil {
				lo, hi = str(m["start"]), str(m["end"])
				if hi == "" {
					hi = "~"
				}
			}
			return compare(op, hi < val, lo > val && !strings.HasPrefix(lo, val))
		}
		parts := strings.Split(val, "|")
		if m != nil {
			if len(parts) > 1 && parts[1] != "" && parts[1] != m["system"] || len(parts) > 2 && parts[2] != "" && parts[2] != m["code"] && parts[2] != m["unit"] {
				return false
			}
			x = m["value"]
		}
		a, e := strconv.ParseFloat(str(x), 64)
		b, f := strconv.ParseFloat(parts[0], 64)
		return e == nil && f == nil && compare(op, a < b, a > b)
	}
	return str(x) == want
}
func prefix(s string) (string, string) {
	if len(s) > 2 {
		switch s[:2] {
		case "eq", "ne", "gt", "lt", "ge", "le", "sa", "eb":
			return s[:2], s[2:]
		}
	}
	return "eq", s
}
func compare(op string, less, greater bool) bool {
	switch op {
	case "ne":
		return less || greater
	case "gt", "sa":
		return greater
	case "ge":
		return !less
	case "lt", "eb":
		return less
	case "le":
		return !greater
	}
	return !less && !greater
}
