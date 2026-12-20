package devfhir

import (
	"os"
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

// The public package test is opt-in so ordinary tests stay offline.
func TestNLCorePatient(t *testing.T) {
	if os.Getenv("DEVFHIR_TEST_NL_CORE") != "1" {
		t.Skip("set DEVFHIR_TEST_NL_CORE=1 to load the Nictiz package")
	}
	s := New()
	cfg := PackageConfig{Packages: []Package{{Name: "nictiz.fhir.nl.r4.nl-core", Version: "0.12.1-beta.1"}}, CacheDir: os.Getenv("DEVFHIR_TEST_CACHE"), Offline: os.Getenv("DEVFHIR_TEST_OFFLINE") == "1"}
	const url = "http://nictiz.nl/fhir/StructureDefinition/nl-core-Patient"
	if err := s.LoadValidation(nil, map[string][]string{"Patient": {url}}, cfg); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	good := `{"resourceType":"Patient","gender":"female","name":[{"use":"official","family":"Test"}],"address":[{"line":["Example 1"]}],"telecom":[{"system":"email","value":"test@example.org"}],"deceasedBoolean":false,"multipleBirthInteger":1}`
	if issue := testutil.FirstIssue(t, testutil.Call(t, s, "POST", "/Patient/$validate", good, 200)); issue["severity"] != "information" {
		t.Fatal(issue)
	}
	testutil.Call(t, s, "POST", "/Patient", good, 201)
	for _, tt := range []struct{ fields, path string }{
		{`"gender":"bad"`, "Patient.gender"},
		{`"name":[{"use":"usual"}]`, "Patient.name[0].given"},
		{`"name":[{"use":"official"},{"use":"official"},{"use":"official"}]`, "Patient.name"},
		{`"gender":"male","_gender":{"extension":[{"url":"http://nictiz.nl/fhir/StructureDefinition/ext-CodeSpecification","valueString":"x"}]}`, "Patient.gender.extension[0].value[x]"},
		{`"name":[{"use":"official","family":"Test","_family":{"extension":[{"url":"http://hl7.org/fhir/StructureDefinition/humanname-own-name","valueBoolean":true}]}}]`, "Patient.name[0].family.extension[0].value[x]"},
	} {
		body := `{"resourceType":"Patient",` + tt.fields + `}`
		result := testutil.Call(t, s, "POST", "/Patient/$validate", body, 200)
		issue := testutil.FirstIssue(t, result)
		if len(result["issue"].([]any)) != 1 || issue["severity"] != "error" || issue["expression"].([]any)[0] != tt.path {
			t.Fatal(result)
		}
		testutil.Call(t, s, "POST", "/Patient", body, 422)
	}
	if testutil.Call(t, s, "GET", "/Patient", "", 200)["total"] != float64(1) {
		t.Fatal("invalid patient persisted")
	}
	if err := s.ConfigureValidation(nil, map[string][]string{"Patient": {url}}, cfg, ValidationOptions{FHIRPath: true}); err != nil {
		t.Fatal(err)
	}
	warnings := map[string]bool{}
	for _, raw := range testutil.Call(t, s, "POST", "/Patient/$validate", good, 200)["issue"].([]any) {
		i := raw.(Resource)
		if i["severity"] != "warning" || i["code"] != "invariant" {
			t.Fatal(i)
		}
		key, _, _ := strings.Cut(i["diagnostics"].(string), ":")
		warnings[key] = true
	}
	if !warnings["dom-6"] || !warnings["nl-core-NameInformation-01"] {
		t.Fatal(warnings)
	}
	testutil.Call(t, s, "POST", "/Patient", good, 201)
}
