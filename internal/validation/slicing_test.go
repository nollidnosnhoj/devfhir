package validation_test

import (
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir"
	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestSlicesAndExtensions(t *testing.T) {
	patient := `{"resourceType":"StructureDefinition","url":"urn:patient","type":"Patient","differential":{"element":[
 {"path":"Patient.extension","max":"*","type":[{"code":"Extension"}],"slicing":{"discriminator":[{"type":"value","path":"url"}],"rules":"open"}},
 {"id":"Patient.extension:favorite","path":"Patient.extension","sliceName":"favorite","min":1,"max":"1","type":[{"code":"Extension","profile":["urn:favorite"]}]},
 {"path":"Patient.identifier","max":"*","type":[{"code":"Identifier"}],"slicing":{"discriminator":[{"type":"value","path":"system"}],"rules":"closed"}},
 {"path":"Patient.identifier","id":"Patient.identifier:mrn","sliceName":"mrn","min":1,"max":"1"},
 {"path":"Patient.identifier.system","id":"Patient.identifier:mrn.system","fixedUri":"urn:mrn"},
 {"path":"Patient.identifier.value","min":1,"type":[{"code":"string"}]}
 ]}}`
	ext := `{"resourceType":"StructureDefinition","url":"urn:favorite","type":"Extension","differential":{"element":[
 {"path":"Extension.url","fixedUri":"urn:favorite"},
 {"path":"Extension.value[x]","min":1,"max":"1","type":[{"code":"string"}]}
 ]}}`
	dir := testutil.WriteDefinitions(t, patient, ext)
	for _, release := range []string{"STU3", "R4", "R5"} {
		s, err := devfhir.NewWithVersion(release)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.LoadProfiles([]string{dir}, map[string][]string{"Patient": {"urn:patient"}}); err != nil {
			t.Fatal(err)
		}
		s.ValidationMode = devfhir.ValidationStrict
		valid := `{"resourceType":"Patient","extension":[{"url":"urn:favorite","valueString":"Joe"},{"url":"urn:other","valueBoolean":false}],"identifier":[{"system":"urn:mrn","value":"1"}]}`
		testutil.Call(t, s, "POST", "/Patient", valid, 201)
		for _, change := range [][2]string{{"urn:favorite", "urn:other"}, {"urn:other", "urn:favorite"}, {`,"valueString":"Joe"`, ""}, {"valueString", "valueCode"}, {"urn:mrn", "urn:unknown"}, {`,"value":"1"`, ""}, {`"value":"1"`, `"value":"1"},{"system":"urn:mrn","value":"2"`}} {
			testutil.Call(t, s, "POST", "/Patient", strings.Replace(valid, change[0], change[1], 1), 422)
		}
	}
}

func TestLocalTerminology(t *testing.T) {
	sd := `{"resourceType":"StructureDefinition","url":"urn:obs","type":"Observation","differential":{"element":[
 {"path":"Observation.code","binding":{"strength":"required","valueSet":"urn:vs"}},
 {"path":"Observation.status","binding":{"strength":"extensible","valueSetReference":{"reference":"urn:vs"}}},
 {"path":"Observation.method","binding":{"strength":"required","valueSet":"urn:missing"}}
 ]}}`
	vs := `{"resourceType":"ValueSet","url":"urn:vs","expansion":{"contains":[{"system":"urn:sys","contains":[{"code":"a"}]}]}}`
	s := devfhir.New()
	if err := s.LoadProfiles([]string{testutil.WriteDefinitions(t, sd, vs)}, map[string][]string{"Observation": {"urn:obs"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = devfhir.ValidationStrict
	testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation","code":{"coding":[{"system":"urn:sys","code":"z"},{"system":"urn:sys","code":"a"}]}}`, 201)
	testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation","code":{"coding":[{"system":"urn:wrong","code":"a"}]}}`, 422)
	result := testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation","status":"zzz","method":{"text":"example"}}`, 201, "Prefer", "return=OperationOutcome")
	if testutil.FirstIssue(t, result)["severity"] != "warning" || len(result["issue"].([]any)) != 2 {
		t.Fatal(result)
	}
}

func TestOrderedPatternSlices(t *testing.T) {
	dir := testutil.WriteDefinitions(t, `{"resourceType":"StructureDefinition","type":"Observation","url":"urn:ordered","snapshot":{"element":[
 {"path":"Observation.category","max":"*","slicing":{"discriminator":[{"type":"pattern","path":"$this"}],"ordered":true,"rules":"openAtEnd"}},
 {"path":"Observation.category","sliceName":"one","min":1,"patternCodeableConcept":{"coding":[{"code":"a"}]}},
 {"path":"Observation.category","sliceName":"two","min":1,"patternCodeableConcept":{"coding":[{"code":"b"}]}}
 ]}}`)
	s := devfhir.New()
	if err := s.LoadProfiles([]string{dir}, map[string][]string{"Observation": {"urn:ordered"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = devfhir.ValidationStrict
	a := `{"coding":[{"code":"a","display":"First"}]}`
	b := `{"coding":[{"code":"b"}]}`
	other := `{"text":"other"}`
	for _, tt := range []struct {
		parts  []string
		status int
	}{
		{[]string{a, b, other}, 201}, {[]string{b, a}, 422}, {[]string{a, other, b}, 422}, {[]string{a, other}, 422},
	} {
		testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation","category":[`+strings.Join(tt.parts, ",")+`]}`, tt.status)
	}
}
