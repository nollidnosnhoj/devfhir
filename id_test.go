package devfhir

import (
	"regexp"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestGeneratedIDs(t *testing.T) {
	hex := regexp.MustCompile(`^[0-9a-f]{32}$`)
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for version := range versions {
		t.Run(version, func(t *testing.T) {
			s, err := NewWithVersion(version)
			if err != nil {
				t.Fatal(err)
			}
			create := func() string {
				return testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient"}`, 201)["id"].(string)
			}
			if id := create(); !hex.MatchString(id) {
				t.Fatal(id)
			}
			if err := s.SetIDFormat("UUID"); err != nil {
				t.Fatal(err)
			}
			if id := create(); !uuid.MatchString(id) {
				t.Fatal(id)
			}
			for _, kind := range []string{"transaction", "batch"} {
				b := testutil.Call(t, s, "POST", "/", `{"resourceType":"Bundle","type":"`+kind+`","entry":[
 {"request":{"method":"POST","url":"Observation"},"resource":{"resourceType":"Observation","subject":{"reference":"urn:uuid:patient"}}},
 {"fullUrl":"urn:uuid:patient","request":{"method":"POST","url":"Patient"},"resource":{"resourceType":"Patient"}}]}`, 200)
				entries := b["entry"].([]any)
				for _, item := range entries {
					e := item.(Resource)
					r := e["resource"].(Resource)
					id := r["id"].(string)
					path := "/" + r["resourceType"].(string) + "/" + id
					if !uuid.MatchString(id) || e["response"].(Resource)["location"] != "http://example.com"+path+"/_history/1" {
						t.Fatal(e)
					}
					testutil.Call(t, s, "GET", path, "", 200)
				}
				if kind == "transaction" {
					patient := entries[1].(Resource)["resource"].(Resource)
					observation := entries[0].(Resource)["resource"].(Resource)
					if observation["subject"].(Resource)["reference"] != "Patient/"+patient["id"].(string) {
						t.Fatal(b)
					}
				}
			}
			testutil.Call(t, s, "PUT", "/Patient/client-id", `{"resourceType":"Patient","id":"client-id"}`, 201)
			testutil.Call(t, s, "GET", "/Patient/client-id", "", 200)
		})
	}
}
