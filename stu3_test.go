package devfhir

import "testing"

func TestSTU3NarrowedChoice(t *testing.T) {
	const profile = `{"resourceType":"StructureDefinition","url":"urn:pulse","type":"Observation","snapshot":{"element":[
 {"id":"Observation.valueQuantity:valueQuantity","path":"Observation.valueQuantity","sliceName":"valueQuantity","base":{"path":"Observation.value[x]","max":"1"},"type":[{"code":"Quantity"}]},
 {"id":"Observation.value[x]:valueQuantity.unit","path":"Observation.valueQuantity.unit","min":1,"fixedString":"/min"}
 ]}}`
	s, err := NewWithVersion("STU3")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureValidation([]string{writeDefinitions(t, profile)}, nil, PackageConfig{}, ValidationOptions{SupportedProfiles: []string{"urn:pulse"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	if got := call(t, s, "GET", "/metadata", "", 200)["profile"].([]any)[0].(Resource)["reference"]; got != "urn:pulse" {
		t.Fatal(got)
	}
	const prefix = `{"resourceType":"Observation","meta":{"profile":["urn:pulse"]},`
	call(t, s, "POST", "/Observation", prefix+`"valueQuantity":{"unit":"/min"}}`, 201)
	for _, value := range []string{`"valueString":"60"`, `"valueQuantity":{"value":60}`, `"valueQuantity":{"unit":"kg"}`} {
		call(t, s, "POST", "/Observation", prefix+value+"}", 422)
	}
}

func TestSTU3ManifestCompatibility(t *testing.T) {
	p := Package{"example", "1.0.0"}
	idx := packageIndex{Name: p.Name, Version: p.Version, FHIRVersions: []string{"3.0.1"}}
	for release := range versions {
		s, err := NewWithVersion(release)
		if err != nil {
			t.Fatal(err)
		}
		if err := idx.check(p, s.catalog); (err == nil) != (release == "STU3") {
			t.Fatal(release, err)
		}
	}
}
