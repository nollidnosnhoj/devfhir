// Package devfhir provides an ephemeral JSON FHIR test server.
package devfhir

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"time"

	"github.com/hashicorp/go-memdb"
)

var validID = regexp.MustCompile(`^[A-Za-z0-9.-]{1,64}$`)

type Resource = map[string]any

type Server struct {
	uuidIDs           bool
	mux               *http.ServeMux
	basePath          string
	includeAliases    map[string]map[string][]include
	supportedProfiles []string
	Validator         Validator
	dynamic           bool
	ValidationMode    ValidationMode
	Profiles          map[string][]string
	catalog           *catalog
	db                *memdb.MemDB
	ConfiguredQueries map[string]Query
	Queries           map[string]Handler
	ParamQueries      map[string]ParamHandler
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
	s := &Server{
		Profiles:          map[string][]string{},
		catalog:           c,
		db:                db,
		ConfiguredQueries: map[string]Query{},
		Queries:           map[string]Handler{},
		ParamQueries:      map[string]ParamHandler{},
		Client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	s.mux = s.routes()
	return s, nil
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
	statement := Resource{
		"resourceType":   "CapabilityStatement",
		"status":         "active",
		"date":           "2026-01-01",
		"kind":           "instance",
		"software":       Resource{"name": "devfhir"},
		"implementation": Resource{"description": "In-memory development server"},
		"fhirVersion":    versions[s.catalog.version],
		"format":         []string{"json"},
		"rest":           []Resource{rest},
	}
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
