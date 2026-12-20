package devfhir

import (
	"os"
	"strings"
	"testing"
)

// The public package test is opt-in so ordinary tests stay offline.
func TestNLCorePatient(t *testing.T) {
	if os.Getenv("DEVFHIR_TEST_NL_CORE") != "1" {
		t.Skip("set DEVFHIR_TEST_NL_CORE=1 to load the Nictiz package")
	}
	s := New()
	cfg := PackageConfig{Packages: []Package{{"nictiz.fhir.nl.r4.nl-core", "0.12.1-beta.1"}}, CacheDir: os.Getenv("DEVFHIR_TEST_CACHE"), Offline: os.Getenv("DEVFHIR_TEST_OFFLINE") == "1"}
	const url = "http://nictiz.nl/fhir/StructureDefinition/nl-core-Patient"
	if err := s.LoadValidation(nil, map[string][]string{"Patient": {url}}, cfg); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	good := `{"resourceType":"Patient","gender":"female","name":[{"use":"official","family":"Test"}],"address":[{"line":["Example 1"]}],"telecom":[{"system":"email","value":"test@example.org"}],"deceasedBoolean":false,"multipleBirthInteger":1}`
	if issue := firstIssue(t, call(t, s, "POST", "/Patient/$validate", good, 200)); issue["severity"] != "information" {
		t.Fatal(issue)
	}
	call(t, s, "POST", "/Patient", good, 201)
	for _, tt := range []struct{ fields, path string }{
		{`"gender":"bad"`, "Patient.gender"},
		{`"name":[{"use":"usual"}]`, "Patient.name[0].given"},
		{`"name":[{"use":"official"},{"use":"official"},{"use":"official"}]`, "Patient.name"},
		{`"gender":"male","_gender":{"extension":[{"url":"http://nictiz.nl/fhir/StructureDefinition/ext-CodeSpecification","valueString":"x"}]}`, "Patient.gender.extension[0].value[x]"},
		{`"name":[{"use":"official","family":"Test","_family":{"extension":[{"url":"http://hl7.org/fhir/StructureDefinition/humanname-own-name","valueBoolean":true}]}}]`, "Patient.name[0].family.extension[0].value[x]"},
	} {
		body := `{"resourceType":"Patient",` + tt.fields + `}`
		result := call(t, s, "POST", "/Patient/$validate", body, 200)
		issue := firstIssue(t, result)
		if len(result["issue"].([]any)) != 1 || issue["severity"] != "error" || issue["expression"].([]any)[0] != tt.path {
			t.Fatal(result)
		}
		call(t, s, "POST", "/Patient", body, 422)
	}
	if call(t, s, "GET", "/Patient", "", 200)["total"] != float64(1) {
		t.Fatal("invalid patient persisted")
	}
	if err := s.ConfigureValidation(nil, map[string][]string{"Patient": {url}}, cfg, ValidationOptions{FHIRPath: true}); err != nil {
		t.Fatal(err)
	}
	warnings := map[string]bool{}
	for _, raw := range call(t, s, "POST", "/Patient/$validate", good, 200)["issue"].([]any) {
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
	call(t, s, "POST", "/Patient", good, 201)
}

func TestDatatypeDiscriminators(t *testing.T) {
	dir := writeDefinitions(t,
		`{"resourceType":"StructureDefinition","url":"urn:name","type":"HumanName","differential":{"element":[
 {"path":"HumanName.use","patternCode":"usual"},{"path":"HumanName.given","min":1}]}}`,
		`{"resourceType":"StructureDefinition","url":"urn:email","type":"ContactPoint","differential":{"element":[
 {"path":"ContactPoint.system","min":1,"fixedCode":"email"},{"path":"ContactPoint.value","min":1}]}}`,
		`{"resourceType":"ValueSet","url":"urn:roles","compose":{"include":[{"system":"urn:s","concept":[{"code":"a"}]}]}}`,
		`{"resourceType":"StructureDefinition","url":"urn:patient","type":"Patient","snapshot":{"element":[
 {"path":"Patient.name","slicing":{"discriminator":[{"type":"value","path":"use"}],"rules":"open"}},
 {"path":"Patient.name","sliceName":"usual","type":[{"code":"HumanName","profile":["urn:name"]}]},
 {"path":"Patient.telecom","slicing":{"discriminator":[{"type":"profile","path":"$this"}],"rules":"closed"}},
 {"path":"Patient.telecom","sliceName":"email","type":[{"code":"ContactPoint","profile":["urn:email"]}]},
 {"path":"Patient.deceased[x]","type":[{"code":"boolean"},{"code":"dateTime"}],"slicing":{"discriminator":[{"type":"type","path":"$this"}],"rules":"closed"}},
 {"path":"Patient.deceased[x]","sliceName":"flag","type":[{"code":"boolean"}]},
 {"path":"Patient.contact.name","type":[{"code":"HumanName","profile":["urn:name"]}]},
 {"path":"Patient.contact.relationship","slicing":{"discriminator":[{"type":"value","path":"$this"}],"rules":"closed"}},
 {"path":"Patient.contact.relationship","sliceName":"role","binding":{"strength":"required","valueSet":"urn:roles"}}
 ]}}`)
	s := New()
	if err := s.LoadProfiles([]string{dir}, map[string][]string{"Patient": {"urn:patient"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	good := `{"resourceType":"Patient","name":[{"use":"usual","given":["A"]}],"telecom":[{"system":"email","value":"a@example.org"}],"deceasedBoolean":false,"contact":[{"name":{"use":"usual","given":["B"]},"relationship":[{"coding":[{"system":"urn:s","code":"a"}]}]}]}`
	call(t, s, "POST", "/Patient", good, 201)
	for _, change := range [][2]string{{`,"given":["A"]`, ""}, {`,"given":["B"]`, ""}, {"email", "phone"}, {`,"value":"a@example.org"`, ""}, {`"deceasedBoolean":false`, `"deceasedDateTime":"2020"`}, {"urn:s", "urn:other"}} {
		call(t, s, "POST", "/Patient", strings.Replace(good, change[0], change[1], 1), 422)
	}
}

func TestPrimitiveArrays(t *testing.T) {
	dir := writeDefinitions(t, `{"resourceType":"StructureDefinition","url":"urn:p","type":"Patient","snapshot":{"element":[
 {"path":"Patient.name.given","max":"*","type":[{"code":"string"}]},
 {"path":"Patient.name.given.extension","max":"1","base":{"max":"*"},"type":[{"code":"Extension"}]},
 {"path":"Patient.name.given.extension.url","min":1,"fixedUri":"urn:test"}]}}`)
	s := New()
	if err := s.LoadProfiles([]string{dir}, map[string][]string{"Patient": {"urn:p"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	good := `{"resourceType":"Patient","name":[{"given":["Alex",null],"_given":[null,{"extension":[{"url":"urn:test","valueString":"B"}]}]}]}`
	call(t, s, "POST", "/Patient", good, 201)
	for _, bad := range []string{strings.Replace(good, "urn:test", "urn:bad", 1), strings.Replace(good, "null,{", "{", 1), strings.Replace(good, `"Alex"`, "null", 1)} {
		call(t, s, "POST", "/Patient", bad, 422)
	}
}
