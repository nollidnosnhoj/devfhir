// Package devfhir provides an ephemeral JSON FHIR test server.
package devfhir

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-memdb"
)

//go:embed catalog.json
var definitions []byte
var catalog map[string]map[string]map[string][]string
var versions = map[string]string{"stu3": "3.0.2", "r4": "4.0.1", "r5": "5.0.0"}
var validID = regexp.MustCompile(`^[A-Za-z0-9.-]{1,64}$`)

func init() {
	if err := json.Unmarshal(definitions, &catalog); err != nil {
		panic(err)
	}
}

type Resource = map[string]any
type Server struct {
	db                *memdb.MemDB
	ConfiguredQueries map[string]Query
	Queries           map[string]Handler
	Client            *http.Client
}
type revision struct {
	Body   Resource
	Method string
	At     time.Time
	Status int
}
type record struct {
	Key     string
	History []revision
}

func (r *record) latest() revision { return r.History[len(r.History)-1] }
func New() *Server {
	db, err := memdb.NewMemDB(&memdb.DBSchema{Tables: map[string]*memdb.TableSchema{"docs": {Name: "docs", Indexes: map[string]*memdb.IndexSchema{"id": {Name: "id", Unique: true, Indexer: &memdb.StringFieldIndex{Field: "Key"}}}}}})
	if err != nil {
		panic(err)
	}
	return &Server{db: db, ConfiguredQueries: map[string]Query{}, Queries: map[string]Handler{}, Client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func outcome(code, msg string) Resource {
	return Resource{"resourceType": "OperationOutcome", "issue": []Resource{{"severity": "error", "code": code, "diagnostics": msg}}}
}
func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/fhir+json")
	w.WriteHeader(status)
	if body != nil {
		json.NewEncoder(w).Encode(body)
	}
}
func fail(w http.ResponseWriter, status int, msg string) {
	code := map[int]string{400: "invalid", 404: "not-found", 405: "not-supported", 410: "deleted", 412: "conflict", 500: "exception", 502: "exception"}[status]
	send(w, status, outcome(code, msg))
}
func metadata(v string) Resource {
	var names []string
	for k := range catalog[v] {
		names = append(names, k)
	}
	sort.Strings(names)
	var resources []Resource
	for _, k := range names {
		var actions, params []Resource
		for _, a := range []string{"read", "vread", "create", "update", "delete", "history-instance", "history-type", "search-type"} {
			actions = append(actions, Resource{"code": a})
		}
		for name, spec := range catalog[v][k] {
			params = append(params, Resource{"name": name, "type": spec[0]})
		}
		sort.Slice(params, func(i, j int) bool { return params[i]["name"].(string) < params[j]["name"].(string) })
		resources = append(resources, Resource{"type": k, "interaction": actions, "versioning": "versioned-update", "updateCreate": true, "searchParam": params})
	}
	return Resource{"resourceType": "CapabilityStatement", "status": "active", "date": "2026-01-01", "kind": "instance", "software": Resource{"name": "devfhir"}, "implementation": Resource{"description": "In-memory development server"}, "fhirVersion": versions[v], "format": []string{"json"}, "rest": []Resource{{"mode": "server", "interaction": []Resource{{"code": "batch"}, {"code": "transaction"}}, "resource": resources}}}
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	v := strings.Trim(r.URL.Path, "/")
	if versions[v] != "" && r.Method == "POST" {
		s.bundle(w, r, v)
		return
	}
	s.interact(w, r, nil, "")
}
func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}
func (s *Server) interact(w http.ResponseWriter, r *http.Request, shared *memdb.Txn, assigned string) {
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	v := p[0]
	if versions[v] == "" || len(p) < 2 {
		fail(w, 404, "Use /stu3, /r4 or /r5 followed by /metadata or /ResourceType")
		return
	}
	if len(p) == 2 && p[1] == "metadata" && r.Method == "GET" {
		send(w, 200, metadata(v))
		return
	}
	typ := p[1]
	if catalog[v][typ] == nil {
		fail(w, 404, "Unknown resource type for "+v)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	base := scheme + "://" + r.Host + "/" + v + "/" + typ

	if len(p) == 2 && r.Method == "GET" || len(p) == 3 && p[2] == "_search" && (r.Method == "POST" || r.Method == "GET") {
		if err := r.ParseForm(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if r.Method == "POST" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			fail(w, 400, "Use form-encoded search parameters")
			return
		}
		s.search(w, r, v, typ, base)
		return
	}
	if r.Method == "GET" && (len(p) == 3 && p[2] == "_history" || len(p) == 4 && p[3] == "_history") {
		prefix := v + "/" + typ + "/"
		if len(p) == 4 {
			prefix += p[2]
		}
		tx := s.db.Txn(false)
		defer tx.Abort()
		entries := []Resource{}
		for _, doc := range scan(tx, prefix) {
			if len(p) == 4 && doc.Key != prefix {
				continue
			}
			path := strings.TrimPrefix(doc.Key, v+"/")
			for i, h := range doc.History {
				target := path
				if h.Method == "POST" {
					target = typ
				}
				e := Resource{"fullUrl": strings.TrimSuffix(base, typ) + path, "request": Resource{"method": h.Method, "url": target}, "response": Resource{"status": strconv.Itoa(h.Status), "lastModified": h.At, "etag": etag(i + 1)}}
				if h.Body != nil {
					e["resource"] = h.Body
				}
				entries = append(entries, e)
			}
		}
		sort.Slice(entries, func(i, j int) bool {
			return entries[i]["response"].(Resource)["lastModified"].(time.Time).After(entries[j]["response"].(Resource)["lastModified"].(time.Time))
		})
		send(w, 200, Resource{"resourceType": "Bundle", "type": "history", "entry": entries, "total": len(entries)})
		return
	}
	var id string
	switch {
	case len(p) == 2 && r.Method == "POST":
		id = assigned
		if id == "" {
			id = newID()
		}
	case len(p) == 3 || len(p) == 5 && p[3] == "_history" && r.Method == "GET":
		id = p[2]
		if !validID.MatchString(id) || id == "." || id == ".." {
			fail(w, 400, "Invalid id")
			return
		}
		if r.Method != "GET" && r.Method != "PUT" && r.Method != "DELETE" {
			fail(w, 405, "Unsupported method")
			return
		}
	default:
		fail(w, 405, "Unsupported interaction")
		return
	}
	if r.URL.RawQuery != "" && r.Method != "GET" {
		fail(w, 400, "Conditional writes are unsupported")
		return
	}
	if r.Header.Get("If-None-Exist") != "" {
		fail(w, 400, "Conditional create is unsupported")
		return
	}
	var body Resource
	if r.Method == "POST" || r.Method == "PUT" {
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body["resourceType"] != typ || r.Method == "PUT" && body["id"] != id {
			fail(w, 400, "Expected one matching JSON resource with matching id for PUT")
			return
		}
	}
	key := v + "/" + typ + "/" + id
	tx := shared
	if tx == nil {
		tx = s.db.Txn(r.Method != "GET")
		defer tx.Abort()
	}
	raw, _ := tx.First("docs", "id", key)
	doc := &record{Key: key}
	if raw != nil {
		doc = raw.(*record)
	}
	n := len(doc.History)
	if r.Method == "GET" {
		if len(p) == 5 {
			n, _ = strconv.Atoi(p[4])
		}
		if n < 1 || n > len(doc.History) {
			fail(w, 404, "Resource version not found")
			return
		}
		h := doc.History[n-1]
		headers(w, n, h.At)
		if h.Body == nil {
			fail(w, 410, "Resource deleted")
			return
		}
		if r.Header.Get("If-None-Match") == etag(n) {
			w.WriteHeader(304)
			return
		}
		send(w, 200, h.Body)
		return
	}
	exists := n > 0 && doc.latest().Body != nil
	if match := r.Header.Get("If-Match"); match != "" && (!exists || match != "*" && match != etag(n)) {
		fail(w, 412, "Version conflict")
		return
	}
	now := time.Now().UTC()
	status := 200
	if r.Method == "DELETE" {
		if !exists {
			send(w, 204, nil)
			return
		}
		status = 204
	} else {
		if !exists {
			status = 201
		}
		meta, _ := body["meta"].(Resource)
		if meta == nil {
			meta = Resource{}
		}
		meta["versionId"] = strconv.Itoa(n + 1)
		meta["lastUpdated"] = now.Format(time.RFC3339Nano)
		body["meta"] = meta
		body["id"] = id
	}
	next := &record{key, append(doc.History[:n:n], revision{body, r.Method, now, status})}
	if err := tx.Insert("docs", next); err != nil {
		fail(w, 500, err.Error())
		return
	}
	if shared == nil {
		tx.Commit()
	}
	headers(w, n+1, now)
	w.Header().Set("Location", base+"/"+id+"/_history/"+strconv.Itoa(n+1))
	if status == 204 || r.Header.Get("Prefer") == "return=minimal" {
		send(w, status, nil)
		return
	}
	send(w, status, body)
}
func etag(n int) string { return fmt.Sprintf(`W/"%d"`, n) }
func headers(w http.ResponseWriter, n int, t time.Time) {
	w.Header().Set("ETag", etag(n))
	w.Header().Set("Last-Modified", t.Format(http.TimeFormat))
}
func scan(tx *memdb.Txn, prefix string) []*record {
	it, _ := tx.Get("docs", "id_prefix", prefix)
	var docs []*record
	for obj := it.Next(); obj != nil; obj = it.Next() {
		docs = append(docs, obj.(*record))
	}
	return docs
}
