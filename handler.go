package devfhir

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/go-memdb"
)

// Handler returns all matching resources before sorting, inclusion and paging.
// The database snapshot is scoped to the requested release and handler call.
type Handler func(ctx context.Context, db *DB, release, resourceType string, params url.Values) ([]Resource, error)

// DB provides read-only access to current resources. Returned documents are
// detached copies so handlers can safely customize their response.
type DB struct {
	tx      *memdb.Txn
	release string
}

// Get returns a current resource by type and logical ID.
func (db *DB) Get(typ, id string) (Resource, bool) {
	if catalog[db.release][typ] == nil || !validID.MatchString(id) {
		return nil, false
	}
	obj, _ := db.tx.First("docs", "id", db.release+"/"+typ+"/"+id)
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
	if catalog[db.release][typ] == nil {
		return nil, fmt.Errorf("unknown resource type %q", typ)
	}
	for k, vals := range filters {
		if err := validateFilter(db.release, typ, k, vals); err != nil {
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
	for _, doc := range scan(db.tx, db.release+"/"+typ+"/") {
		if b := doc.latest().Body; b != nil && matchesAll(db.release, typ, b, filters) {
			matches = append(matches, b)
		}
	}
	return matches
}

func validateFilter(v, typ, k string, vals []string) error {
	code, mod, _ := strings.Cut(k, ":")
	spec := parameter(v, typ, code)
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
