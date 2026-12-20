package validation_test

import (
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir"
	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestDatatypeDiscriminators(t *testing.T) {
	dir := testutil.WriteDefinitions(t,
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
	s := devfhir.New()
	if err := s.LoadProfiles([]string{dir}, map[string][]string{"Patient": {"urn:patient"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = devfhir.ValidationStrict
	good := `{"resourceType":"Patient","name":[{"use":"usual","given":["A"]}],"telecom":[{"system":"email","value":"a@example.org"}],"deceasedBoolean":false,"contact":[{"name":{"use":"usual","given":["B"]},"relationship":[{"coding":[{"system":"urn:s","code":"a"}]}]}]}`
	testutil.Call(t, s, "POST", "/Patient", good, 201)
	for _, change := range [][2]string{{`,"given":["A"]`, ""}, {`,"given":["B"]`, ""}, {"email", "phone"}, {`,"value":"a@example.org"`, ""}, {`"deceasedBoolean":false`, `"deceasedDateTime":"2020"`}, {"urn:s", "urn:other"}} {
		testutil.Call(t, s, "POST", "/Patient", strings.Replace(good, change[0], change[1], 1), 422)
	}
}

func TestPrimitiveArrays(t *testing.T) {
	dir := testutil.WriteDefinitions(t, `{"resourceType":"StructureDefinition","url":"urn:p","type":"Patient","snapshot":{"element":[
 {"path":"Patient.name.given","max":"*","type":[{"code":"string"}]},
 {"path":"Patient.name.given.extension","max":"1","base":{"max":"*"},"type":[{"code":"Extension"}]},
 {"path":"Patient.name.given.extension.url","min":1,"fixedUri":"urn:test"}]}}`)
	s := devfhir.New()
	if err := s.LoadProfiles([]string{dir}, map[string][]string{"Patient": {"urn:p"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = devfhir.ValidationStrict
	good := `{"resourceType":"Patient","name":[{"given":["Alex",null],"_given":[null,{"extension":[{"url":"urn:test","valueString":"B"}]}]}]}`
	testutil.Call(t, s, "POST", "/Patient", good, 201)
	for _, bad := range []string{strings.Replace(good, "urn:test", "urn:bad", 1), strings.Replace(good, "null,{", "{", 1), strings.Replace(good, `"Alex"`, "null", 1)} {
		testutil.Call(t, s, "POST", "/Patient", bad, 422)
	}
}
