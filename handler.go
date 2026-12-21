package devfhir

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/go-memdb"
)

// Handler returns all matching resources before sorting, inclusion and paging.
// The database snapshot is scoped to the configured release and handler call.
type Handler func(ctx context.Context, db *DB, resourceType string, params url.Values) ([]Resource, error)

// ParamHandler returns the complete local search parameters, including result
// controls. It may edit params in place. The input excludes _query.
type ParamHandler func(ctx context.Context, resourceType string, params url.Values) (url.Values, error)

// DB provides read-only access to current resources. Returned documents are
// detached copies so handlers can safely customize their response.
type DB struct {
	tx      *memdb.Txn
	catalog *catalog
}

// Version reports the configured release (STU3, R4 or R5).
func (db *DB) Version() string { return db.catalog.version }

// Get returns a current resource by type and logical ID.
func (db *DB) Get(typ, id string) (Resource, bool) {
	if db.catalog.resources[typ] == nil || !validID.MatchString(id) {
		return nil, false
	}
	obj, _ := db.tx.First("docs", "id", typ+"/"+id)
	if obj == nil {
		return nil, false
	}
	b := obj.(*record).latest().Body
	if b == nil {
		return nil, false
	}
	return cloneJSON(b).(Resource), true
}

// All returns all current resources of a type, or nil for an unknown type.
func (db *DB) All(typ string) []Resource {
	results, _ := db.Search(typ, nil)
	return results
}

// Search accepts local FHIR filters only. Result controls belong to the HTTP request.
func (db *DB) Search(typ string, filters url.Values) ([]Resource, error) {
	if db.catalog.resources[typ] == nil {
		return nil, fmt.Errorf("unknown resource type %q", typ)
	}
	for k, vals := range filters {
		if err := db.catalog.validateFilter(typ, k, vals); err != nil {
			return nil, err
		}
	}
	results := db.find(typ, filters)
	for i, b := range results {
		results[i] = cloneJSON(b).(Resource)
	}
	return results, nil
}

func (db *DB) find(typ string, filters url.Values) []Resource {
	var matches []Resource
	for _, doc := range scan(db.tx, typ+"/") {
		if b := doc.latest().Body; b != nil && db.catalog.matchesAll(typ, b, filters) {
			matches = append(matches, b)
		}
	}
	return matches
}

func (c *catalog) validateFilter(typ, k string, vals []string) error {
	code, mod, _ := strings.Cut(k, ":")
	spec := c.parameter(typ, code)
	if spec == nil || !modifier(spec[0], mod) {
		return fmt.Errorf("unsupported search parameter %s", k)
	}
	for _, val := range vals {
		if val == "" || mod == "missing" && val != "true" && val != "false" {
			return fmt.Errorf("invalid value for %s", k)
		}
	}
	return nil
}

func cloneJSON(x any) any {
	switch val := x.(type) {
	case Resource:
		out := make(Resource, len(val))
		for k, item := range val {
			out[k] = cloneJSON(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = cloneJSON(item)
		}
		return out
	default:
		return x
	}
}
