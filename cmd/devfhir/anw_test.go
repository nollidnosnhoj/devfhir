package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// TestANW runs the shipped configuration with the real Nictiz STU3 package.
func TestANW(t *testing.T) {
	if os.Getenv("DEVFHIR_TEST_ANW") != "1" {
		t.Skip("set DEVFHIR_TEST_ANW=1 to load the STU3 ZIB package")
	}
	t.Setenv("FHIR_VERSION", "STU3")
	s, _, err := configure([]string{"-config", "../../examples/anw.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	request := func(t *testing.T, method, path string, body obj, status int) obj {
		t.Helper()
		data, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(data)))
		if w.Code != status {
			t.Fatalf("%s: %d %.500s", path, w.Code, w.Body.String())
		}
		var result obj
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	t.Run("name assembly order", func(t *testing.T) {
		ext := obj{"url": "http://hl7.org/fhir/StructureDefinition/humanname-assembly-order", "valueCode": "NL4"}
		practitioner := obj{"resourceType": "Practitioner", "meta": obj{"profile": []string{"http://fhir.nl/fhir/StructureDefinition/nl-core-practitioner"}}, "name": []obj{{"family": "Example", "extension": []obj{ext}}}}
		request(t, "POST", "/Practitioner", practitioner, 201)
		ext["valueCode"] = "invalid"
		request(t, "POST", "/Practitioner", practitioner, 422)
	})
	meta := request(t, "GET", "/metadata", nil, 200)
	profiles := meta["profile"].([]any)
	if len(profiles) != 12 || meta["fhirVersion"] != "3.0.2" {
		t.Fatal(meta["fhirVersion"], len(profiles))
	}
	code := func(system, c string) obj { return obj{"coding": []obj{{"system": system, "code": c}}} }
	loinc := func(c string) obj { return code("http://loinc.org", c) }
	snomed := func(c string) obj { return code("http://snomed.info/sct", c) }
	q := func(n int, unit string) obj {
		return obj{"value": n, "unit": unit, "system": "http://unitsofmeasure.org", "code": unit}
	}
	subject := obj{"reference": "Patient/test"}
	date := "2026-01-01T10:00:00Z"
	for _, typ := range []string{"Patient", "ValueSet"} {
		path := "/" + typ + "/test"
		request(t, "PUT", path, obj{"resourceType": typ, "id": "test", "status": "active"}, 201)
		request(t, "GET", path, nil, 200)
	}
	if request(t, "GET", "/Patient?_id=test", nil, 200)["total"] != float64(1) {
		t.Fatal("patient lookup failed")
	}
	for _, item := range profiles {
		canonical := item.(obj)["reference"].(string)
		name := canonical[strings.LastIndexByte(canonical, '/')+1:]
		t.Run(name, func(t *testing.T) {
			b := obj{"resourceType": "Observation", "status": "final", "subject": subject, "effectiveDateTime": date}
			if name != "zib-Respiration" && name != "zib-LivingSituation" && name != "nl-core-nursingreport" {
				b["category"] = []obj{code("http://hl7.org/fhir/observation-category", "vital-signs")}
			}
			required := "status"
			switch name {
			case "zib-PulseRate":
				b["code"], b["valueQuantity"] = loinc("8893-0"), q(60, "/min")
			case "zib-BodyTemperature":
				b["code"], b["valueQuantity"] = loinc("8310-5"), q(37, "Cel")
			case "zib-BodyHeight":
				b["code"], b["valueQuantity"] = loinc("8302-2"), q(174, "cm")
			case "zib-BodyWeight":
				b["code"], b["valueQuantity"] = loinc("29463-7"), q(70, "kg")
			case "zib-BloodPressure":
				b["code"] = loinc("85354-9")
				b["component"] = []obj{{"code": loinc("8480-6"), "valueQuantity": q(120, "mm[Hg]")}, {"code": loinc("8462-4"), "valueQuantity": q(80, "mm[Hg]")}}
				required = "component"
			case "zib-Respiration":
				b["code"] = snomed("422834003")
				b["component"] = []obj{{"code": loinc("9279-1"), "valueQuantity": q(15, "{breaths}/min")}}
			case "nl-core-nursingreport":
				b["status"] = "registered"
				b["code"] = snomed("11591000146107")
				b["performer"] = []obj{{"reference": "Practitioner/test"}}
				b["valueString"] = "Example"
				required = "performer"
			case "zib-LivingSituation":
				b["code"] = snomed("365508006")
				b["valueCodeableConcept"] = code("urn:oid:2.16.840.1.113883.2.4.3.11.60.40.4.13.1", "EENGEZW")
			case "zib-Alert":
				b = obj{"resourceType": "Flag", "status": "active", "category": loinc("75323-6"), "code": snomed("432415000"), "subject": subject}
			case "zib-AdvanceDirective":
				b = obj{"resourceType": "Consent", "status": "active", "category": []obj{snomed("11341000146107"), code("urn:oid:2.16.840.1.113883.2.4.3.11.60.40.4.14.1", "NR")}, "patient": subject, "dateTime": date, "policy": []obj{{"uri": "https://example.org/policy"}}}
			case "zib-AllergyIntolerance":
				b = obj{"resourceType": "AllergyIntolerance", "patient": subject, "clinicalStatus": "active", "verificationStatus": "confirmed", "code": snomed("288328004")}
				required = "patient"
			case "nl-time-charge-item":
				b = obj{"resourceType": "ChargeItem", "status": "billable", "subject": subject, "code": code("https://nuts.nl/fhir/CodeSystem/anw-uursoort", "NORMAL"), "quantity": q(30, "min"), "performingOrganization": obj{"reference": "Organization/a"}, "requestingOrganization": obj{"reference": "Organization/b"}, "occurrenceDateTime": date}
				required = "quantity"
			default:
				t.Fatal(name)
			}
			b["meta"] = obj{"profile": []string{canonical}}
			path := "/" + b["resourceType"].(string)
			request(t, "POST", path, b, 201)
			if name == "nl-core-nursingreport" {
				b["status"] = "final"
				request(t, "POST", path, b, 422)
				b["status"] = "registered"
				b["extension"] = []obj{{"url": canonical + "/title", "valueBoolean": true}}
				request(t, "POST", path, b, 422)
				delete(b, "extension")
			}
			if path == "/ChargeItem" {
				for _, field := range []string{"occurrenceDateTime", "performingOrganization", "requestingOrganization"} {
					value := b[field]
					delete(b, field)
					request(t, "POST", path, b, 422)
					b[field] = value
				}
			}
			original := b[required]
			delete(b, required)
			request(t, "POST", path, b, 422)
			if path == "/ChargeItem" {
				return
			}
			query := path + "?patient=test&_profile=" + url.QueryEscape(canonical)
			if path == "/Observation" {
				query += "&_sort=-date&_count=5"
			}
			if got := request(t, "GET", query, nil, 200)["total"]; got != float64(1) {
				t.Fatal(query, got)
			}
			if name == "zib-PulseRate" {
				b[required] = original
				b["effectiveDateTime"] = "2026-02-01T10:00:00Z"
				latest := request(t, "POST", path, b, 201)
				result := request(t, "GET", strings.Replace(query, "_count=5", "_count=1", 1), nil, 200)
				entries := result["entry"].([]any)
				if len(entries) != 1 || entries[0].(obj)["resource"].(obj)["id"] != latest["id"] {
					t.Fatal(result)
				}
			}
		})
	}
}
