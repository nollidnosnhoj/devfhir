// Package devfhir provides an ephemeral JSON FHIR test server.
package devfhir

import (
	"crypto/rand"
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

var validID = regexp.MustCompile(`^[A-Za-z0-9.-]{1,64}$`)

type Resource = map[string]any
type Server struct {
	supportedProfiles []string
	Validator         Validator
	dynamic           bool
	ValidationMode    ValidationMode
	Profiles          map[string][]string
	catalog           *catalog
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

// New creates an R4 server.
func New() *Server {
	s, err := NewWithVersion("R4")
	if err != nil {
		panic(err)
	}
	return s
}

// NewWithVersion creates an isolated STU3, R4 or R5 server.
func NewWithVersion(version string) (*Server, error) {
	c, err := loadCatalog(version)
	if err != nil {
		return nil, err
	}
	schema := &memdb.DBSchema{Tables: map[string]*memdb.TableSchema{}}
	for _, name := range []string{"docs", "validation"} {
		schema.Tables[name] = &memdb.TableSchema{Name: name, Indexes: map[string]*memdb.IndexSchema{
			"id": {Name: "id", Unique: true, Indexer: &memdb.StringFieldIndex{Field: "Key"}},
		}}
	}
	db, err := memdb.NewMemDB(schema)
	if err != nil {
		return nil, err
	}
	return &Server{Profiles: map[string][]string{}, catalog: c, db: db, ConfiguredQueries: map[string]Query{}, Queries: map[string]Handler{}, Client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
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
func (s *Server) metadata() Resource {
	var names []string
	for k := range s.catalog.resources {
		names = append(names, k)
	}
	sort.Strings(names)
	var resources []Resource
	for _, k := range names {
		var actions, params []Resource
		for _, a := range []string{"read", "vread", "create", "update", "delete", "history-instance", "history-type", "search-type"} {
			actions = append(actions, Resource{"code": a})
		}
		for name, spec := range s.catalog.resources[k] {
			params = append(params, Resource{"name": name, "type": spec[0]})
		}
		sort.Slice(params, func(i, j int) bool { return params[i]["name"].(string) < params[j]["name"].(string) })
		resource := Resource{"type": k, "interaction": actions, "versioning": "versioned-update", "updateCreate": true, "searchParam": params}
		if s.validationEnabled() && s.Version() != "STU3" {
			resource["operation"] = []Resource{{"name": "validate", "definition": "http://hl7.org/fhir/OperationDefinition/Resource-validate"}}
		}
		resources = append(resources, resource)
	}
	rest := Resource{"mode": "server", "interaction": []Resource{{"code": "batch"}, {"code": "transaction"}}, "resource": resources}
	statement := Resource{"resourceType": "CapabilityStatement", "status": "active", "date": "2026-01-01", "kind": "instance", "software": Resource{"name": "devfhir"}, "implementation": Resource{"description": "In-memory development server"}, "fhirVersion": versions[s.catalog.version], "format": []string{"json"}, "rest": []Resource{rest}}
	if s.validationEnabled() && s.Version() == "STU3" {
		if len(s.supportedProfiles) > 0 {
			var profiles []Resource
			for _, url := range s.supportedProfiles {
				profiles = append(profiles, Resource{"reference": url})
			}
			statement["profile"] = profiles
		}
		rest["operation"] = []Resource{{"name": "validate", "definition": Resource{"reference": "http://hl7.org/fhir/OperationDefinition/Resource-validate"}}}
	}
	return statement
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if r.URL.Path == "/" && r.Method == "POST" {
		s.bundle(w, r)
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
	if len(p) == 1 && p[0] == "metadata" && r.Method == "GET" {
		send(w, 200, s.metadata())
		return
	}
	typ := p[0]
	if s.catalog.resources[typ] == nil {
		fail(w, 404, "Unknown resource type for "+s.catalog.version)
		return
	}
	if len(p) == 2 && p[1] == "$validate" {
		s.validateOperation(w, r, typ)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	base := scheme + "://" + r.Host + "/" + typ

	if len(p) == 1 && r.Method == "GET" || len(p) == 2 && p[1] == "_search" && (r.Method == "POST" || r.Method == "GET") {
		if err := r.ParseForm(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if r.Method == "POST" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			fail(w, 400, "Use form-encoded search parameters")
			return
		}
		s.search(w, r, typ, base)
		return
	}
	if r.Method == "GET" && (len(p) == 2 && p[1] == "_history" || len(p) == 3 && p[2] == "_history") {
		prefix := typ + "/"
		if len(p) == 3 {
			prefix += p[1]
		}
		tx := s.db.Txn(false)
		defer tx.Abort()
		entries := []Resource{}
		for _, doc := range scan(tx, prefix) {
			if len(p) == 3 && doc.Key != prefix {
				continue
			}
			path := doc.Key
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
	case len(p) == 1 && r.Method == "POST":
		id = assigned
		if id == "" {
			id = newID()
		}
	case len(p) == 2 || len(p) == 4 && p[2] == "_history" && r.Method == "GET":
		id = p[1]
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
	var body, findings Resource
	if r.Method == "POST" || r.Method == "PUT" {
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body["resourceType"] != typ || r.Method == "PUT" && body["id"] != id {
			fail(w, 400, "Expected one matching JSON resource with matching id for PUT")
			return
		}
	}
	key := typ + "/" + id
	tx := shared
	// Only dynamic validation needs to pin a registry to the write transaction.
	if tx == nil && body != nil && s.dynamic {
		tx = s.db.Txn(true)
		defer tx.Abort()
	}
	if body != nil {
		var ok bool
		findings, ok = s.validateWrite(w, r, body, tx)
		if !ok {
			return
		}
	}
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
		if len(p) == 4 {
			n, _ = strconv.Atoi(p[3])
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
	if s.dynamic && (typ == "StructureDefinition" || typ == "ValueSet" || typ == "CodeSystem") {
		if err := s.refreshRegistry(tx); err != nil {
			send(w, 422, outcome("invalid", err.Error()))
			return
		}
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
	if body != nil && s.validationEnabled() && s.ValidationMode != ValidationManual && r.Header.Get("Prefer") == "return=OperationOutcome" {
		if findings == nil {
			findings = validationOutcome(nil)
		}
		send(w, status, findings)
		return
	}
	if b, ok := w.(*bundleResponse); ok {
		b.findings = findings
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

// Version reports the release selected at construction.
func (s *Server) Version() string { return s.catalog.version }
