package devfhir

import (
	"github.com/hashicorp/go-memdb"
	"github.com/nollidnosnhoj/devfhir/internal/validation"
)

// Store the active registry in the same transaction as the conformance resources.
// A failed transaction discards both, including any lazy compilation caches.
type activeRegistry struct {
	Key      string
	Registry Validator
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
	var resources []Resource
	for _, typ := range []string{"StructureDefinition", "ValueSet", "CodeSystem"} {
		for _, doc := range scan(tx, typ+"/") {
			if body := doc.latest().Body; body != nil {
				resources = append(resources, body)
			}
		}
	}
	r, err := validation.WithResources(s.Validator, resources, s.Profiles)
	if err != nil {
		return err
	}
	return tx.Insert("validation", &activeRegistry{"active", r})
}
