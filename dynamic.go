package devfhir

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/hashicorp/go-memdb"
)

// Store the active registry in the same transaction as the conformance resources.
// A failed transaction discards both, including any lazy compilation caches.
type activeRegistry struct {
	Key      string
	Registry *registry
}

func (s *Server) currentValidator(tx *memdb.Txn) Validator {
	if !s.dynamic {
		return s.Validator
	}
	if tx == nil {
		tx = s.db.Txn(false)
		defer tx.Abort()
	}
	if row, _ := tx.First("validation", "id", "active"); row != nil {
		return row.(*activeRegistry).Registry
	}
	return s.Validator
}

func (s *Server) refreshRegistry(tx *memdb.Txn) error {
	base, ok := s.Validator.(*registry)
	if !ok {
		return fmt.Errorf("dynamic validation requires a native registry")
	}
	r := newRegistry(s.catalog)
	r.files = maps.Clone(base.files)
	r.fhirPath = base.fhirPath
	r.terminology = base.terminology
	var profiles []string
	for _, typ := range []string{"StructureDefinition", "ValueSet", "CodeSystem"} {
		for _, doc := range scan(tx, typ+"/") {
			body := doc.latest().Body
			if body == nil {
				continue
			}
			f := canonical{typ, stringField(body, "url"), stringField(body, "version")}
			if f.URL == "" || strings.Contains(f.URL, "|") || r.files[typ+" "+f.URL] != "" {
				return fmt.Errorf("%s requires a unique canonical URL", doc.Key)
			}
			data, err := json.Marshal(body)
			if err != nil {
				return err
			}
			key := "memory:" + doc.Key
			r.memory[key] = data
			r.register(f, key)
			if typ == "StructureDefinition" {
				profiles = append(profiles, f.URL)
			}
		}
	}
	for _, u := range append(profiles, base.local...) {
		if _, err := r.compile(u); err != nil {
			return err
		}
	}
	for _, urls := range s.Profiles {
		for _, u := range urls {
			if _, err := r.compile(u); err != nil {
				return err
			}
		}
	}
	return tx.Insert("validation", &activeRegistry{"active", r})
}
