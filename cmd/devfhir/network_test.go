package main

import (
	"os"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestANWNetwork(t *testing.T) {
	t.Setenv("FHIR_VERSION", "STU3")
	t.Setenv("DEVFHIR_BASE_PATH", "")
	if err := os.Unsetenv("DEVFHIR_BASE_PATH"); err != nil {
		t.Fatal(err)
	}
	args := []string{"-config", "../../examples/anw-network.yaml"}
	s, _, err := configure(args)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"Organization/o":         `{"id":"o","resourceType":"Organization"}`,
		"Practitioner/p":         `{"id":"p","resourceType":"Practitioner"}`,
		"PractitionerRole/r":     `{"id":"r","resourceType":"PractitionerRole","organization":{"reference":"http://example.com/fhir/Organization/o"}}`,
		"PractitionerRole/other": `{"id":"other","resourceType":"PractitionerRole"}`,
		"Patient/a":              `{"id":"a","resourceType":"Patient","generalPractitioner":[{"reference":"Practitioner/p","extension":[{"url":"urn:other","valueReference":{"reference":"PractitionerRole/other"}},{"url":"http://nictiz.nl/fhir/StructureDefinition/practitionerrole-reference","valueReference":{"reference":"PractitionerRole/r"}}]}]}`,
	} {
		testutil.Call(t, s, "PUT", "/fhir/"+path, body, 201)
	}
	for _, q := range []string{"_id=a&_include=PractitionerRole:organization", "practitioner-role=PractitionerRole/r&_include=Patient:general-practitioner&_include=Patient:practitioner-role&_include:iterate=PractitionerRole:organization"} {
		b := testutil.Call(t, s, "GET", "/fhir/Patient?"+q, "", 200)
		want := map[string]string{"Patient/a": "match", "Practitioner/p": "include", "PractitionerRole/r": "include", "Organization/o": "include"}
		if b["total"] != float64(1) {
			t.Fatal(b)
		}
		for _, v := range b["entry"].([]any) {
			e := v.(testutil.Resource)
			res := e["resource"].(testutil.Resource)
			key := res["resourceType"].(string) + "/" + res["id"].(string)
			if e["fullUrl"] != "http://example.com/fhir/"+key || e["search"].(testutil.Resource)["mode"] != want[key] {
				t.Fatal(e)
			}
			delete(want, key)
		}
		if len(want) > 0 {
			t.Fatal(want)
		}
	}
	t.Setenv("DEVFHIR_BASE_PATH", "/env")
	for _, prefix := range []string{"/env", "/flag"} {
		if prefix == "/flag" {
			args = append(args, "-base-path", prefix)
		}
		s, _, err := configure(args)
		if err != nil {
			t.Fatal(err)
		}
		testutil.Call(t, s, "GET", prefix+"/metadata", "", 200)
		testutil.Call(t, s, "GET", "/fhir/metadata", "", 404)
	}
}

func TestIDFormatConfiguration(t *testing.T) {
	t.Setenv("FHIR_VERSION", "STU3")
	t.Setenv("DEVFHIR_BASE_PATH", "/fhir")
	t.Setenv("DEVFHIR_ID_FORMAT", "")
	if err := os.Unsetenv("DEVFHIR_ID_FORMAT"); err != nil {
		t.Fatal(err)
	}
	args := []string{"-config", "../../examples/anw-network.yaml"}
	check := func(length int, flags ...string) {
		t.Helper()
		s, _, err := configure(append(args, flags...))
		if err != nil {
			t.Fatal(err)
		}
		r := testutil.Call(t, s, "POST", "/fhir/Patient", `{"resourceType":"Patient"}`, 201)
		if len(r["id"].(string)) != length {
			t.Fatal(r)
		}
	}
	check(36)
	t.Setenv("DEVFHIR_ID_FORMAT", "hex")
	check(32)
	check(36, "-id-format", "uuid")
	if _, _, err := configure(append(args, "-id-format", "unknown")); err == nil {
		t.Fatal("accepted unknown ID format")
	}
}
