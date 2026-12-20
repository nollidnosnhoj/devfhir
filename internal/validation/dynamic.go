package validation

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

// WithResources builds an isolated snapshot from the startup definitions and
// the conformance resources visible to the current transaction.
func WithResources(validator Validator, resources []Resource, defaults map[string][]string) (Validator, error) {
	base, ok := validator.(*registry)
	if !ok {
		return nil, fmt.Errorf("dynamic validation requires a native registry")
	}
	r := newRegistry(base.release)
	r.files = maps.Clone(base.files)
	r.fhirPath = base.fhirPath
	r.terminology = base.terminology
	var profiles []string
	for _, body := range resources {
		typ := stringField(body, "resourceType")
		key := typ + "/" + stringField(body, "id")
		f := canonical{typ, stringField(body, "url"), stringField(body, "version")}
		if f.URL == "" || strings.Contains(f.URL, "|") || r.files[typ+" "+f.URL] != "" {
			return nil, fmt.Errorf("%s requires a unique canonical URL", key)
		}
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		key = "memory:" + key
		r.memory[key] = data
		r.register(f, key)
		if typ == "StructureDefinition" {
			profiles = append(profiles, f.URL)
		}
	}
	for _, u := range append(profiles, base.local...) {
		if _, err := r.compile(u); err != nil {
			return nil, err
		}
	}
	for _, urls := range defaults {
		for _, u := range urls {
			if _, err := r.compile(u); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}
