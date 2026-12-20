package validation_test

import (
	"testing"

	"github.com/nollidnosnhoj/devfhir"
	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestSTU3NarrowedChoice(t *testing.T) {
	const profile = `{"resourceType":"StructureDefinition","url":"urn:pulse","type":"Observation","snapshot":{"element":[
 {"id":"Observation.valueQuantity:valueQuantity","path":"Observation.valueQuantity","sliceName":"valueQuantity","base":{"path":"Observation.value[x]","max":"1"},"type":[{"code":"Quantity"}]},
 {"id":"Observation.value[x]:valueQuantity.unit","path":"Observation.valueQuantity.unit","min":1,"fixedString":"/min"}
 ]}}`
	s, err := devfhir.NewWithVersion("STU3")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureValidation([]string{testutil.WriteDefinitions(t, profile)}, nil, devfhir.PackageConfig{}, devfhir.ValidationOptions{SupportedProfiles: []string{"urn:pulse"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = devfhir.ValidationStrict
	if got := testutil.Call(t, s, "GET", "/metadata", "", 200)["profile"].([]any)[0].(devfhir.Resource)["reference"]; got != "urn:pulse" {
		t.Fatal(got)
	}
	const prefix = `{"resourceType":"Observation","meta":{"profile":["urn:pulse"]},`
	testutil.Call(t, s, "POST", "/Observation", prefix+`"valueQuantity":{"unit":"/min"}}`, 201)
	for _, value := range []string{`"valueString":"60"`, `"valueQuantity":{"value":60}`, `"valueQuantity":{"unit":"kg"}`} {
		testutil.Call(t, s, "POST", "/Observation", prefix+value+"}", 422)
	}
}
