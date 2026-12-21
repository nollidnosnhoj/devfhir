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

func TestExtensionBinding(t *testing.T) {
	dir := testutil.WriteDefinitions(t,
		`{"resourceType":"ValueSet","url":"urn:order","compose":{"include":[{"system":"urn:system","concept":[{"code":"NL4"}]}]}}`,
		`{"resourceType":"StructureDefinition","url":"urn:practitioner","type":"Practitioner","snapshot":{"element":[
 {"path":"Practitioner.name.extension","type":[{"code":"Extension"}],"binding":{"strength":"required","valueSetReference":{"reference":"urn:order"}}}
 ]}}`)
	for _, v := range []string{"STU3", "R4", "R5"} {
		t.Run(v, func(t *testing.T) {
			s, err := devfhir.NewWithVersion(v)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.LoadProfiles([]string{dir}, map[string][]string{"Practitioner": {"urn:practitioner"}}); err != nil {
				t.Fatal(err)
			}
			s.ValidationMode = devfhir.ValidationStrict
			for value, status := range map[string]int{
				`"valueCode":"NL4"`: 201,
				`"valueCoding":{"system":"urn:system","code":"NL4"}`:                       201,
				`"valueCodeableConcept":{"coding":[{"system":"urn:system","code":"NL4"}]}`: 201,
				`"valueCoding":"NL4"`:                     422,
				`"valueCode":"NL4","valueString":"other"`: 422,
				`"valueCode":"BAD"`:                       422,
				`"valueString":"NL4"`:                     422,
				`"valueCode":"NL4","valueCoding":{"system":"urn:system","code":"NL4"}`: 422,
			} {
				testutil.Call(t, s, "POST", "/Practitioner", `{"resourceType":"Practitioner","name":[{"extension":[{"url":"urn:assembly",`+value+`}]}]}`, status)
			}
		})
	}
}
