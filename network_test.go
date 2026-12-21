package devfhir

import (
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestMountedInteractions(t *testing.T) {
	for version := range versions {
		t.Run(version, func(t *testing.T) {
			s, err := NewWithVersion(version)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"fhir", "/a/../b", "//", "/a//b", "/a?", "/a%2Fb"} {
				if s.SetBasePath(bad) == nil {
					t.Fatalf("accepted %q", bad)
				}
			}
			const base = "/api/fhir"
			const root = "http://example.com" + base + "/"
			if err := s.SetBasePath(base + "/"); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"/metadata", "/Patient", base + "2/Patient"} {
				testutil.Call(t, s, "GET", p, "", 404)
			}
			testutil.Call(t, s, "GET", base+"/metadata", "", 200)
			for _, suffix := range []string{"", "/"} {
				b := testutil.Call(t, s, "POST", base+suffix, `{"resourceType":"Bundle","type":"transaction","entry":[{"request":{"method":"POST","url":"Patient"},"resource":{"resourceType":"Patient"}}]}`, 200, "Prefer", "return=representation")
				e := b["entry"].([]any)[0].(Resource)
				id := e["resource"].(Resource)["id"].(string)
				if e["response"].(Resource)["location"] != root+"Patient/"+id+"/_history/1" {
					t.Fatal(e)
				}
				testutil.Call(t, s, "GET", base+"/Patient/"+id, "", 200)
			}
			b := testutil.Call(t, s, "GET", base+"/Patient?_count=1", "", 200)
			if len(b["link"].([]any)) != 2 {
				t.Fatal(b)
			}
			for _, v := range b["link"].([]any) {
				if !strings.HasPrefix(v.(Resource)["url"].(string), root+"Patient?") {
					t.Fatal(v)
				}
			}
			h := testutil.Call(t, s, "GET", base+"/Patient/_history", "", 200)
			for _, v := range h["entry"].([]any) {
				if !strings.HasPrefix(v.(Resource)["fullUrl"].(string), root+"Patient/") {
					t.Fatal(v)
				}
			}
			testutil.Call(t, s, "POST", base, `{"resourceType":"Bundle","type":"transaction","entry":[{"request":{"method":"POST","url":"Patient"},"resource":{"resourceType":"Patient"}},{"request":{"method":"GET","url":"Patient/missing"}}]}`, 404)
			if b := testutil.Call(t, s, "GET", base+"/Patient", "", 200); b["total"] != float64(2) {
				t.Fatal(b)
			}
		})
	}
}

func TestIterativeIncludes(t *testing.T) {
	for version := range versions {
		t.Run(version, func(t *testing.T) {
			s, err := NewWithVersion(version)
			if err != nil {
				t.Fatal(err)
			}
			for id, next := range map[string]string{"a": "b", "b": "c", "c": "a", "d": "a"} {
				testutil.Call(t, s, "PUT", "/Organization/"+id, `{"resourceType":"Organization","id":"`+id+`","partOf":{"reference":"Organization/`+next+`"}}`, 201)
			}
			for query, want := range map[string]int{"_include=Organization:partof": 2, "_include:iterate=Organization:partof": 3, "_include=Organization:partof&_include:iterate=Organization:partof": 3} {
				b := testutil.Call(t, s, "GET", "/Organization?_id=a&"+query, "", 200)
				if b["total"] != float64(1) || len(b["entry"].([]any)) != want {
					t.Fatal(b)
				}
			}
			testutil.Call(t, s, "GET", "/Patient?_include=PractitionerRole:organization", "", 400)
			testutil.Call(t, s, "GET", "/Patient?_include:iterate=Patient:name", "", 400)
		})
	}
}
