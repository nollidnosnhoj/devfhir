package devfhir

import (
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestPatientRoutes(t *testing.T) {
	for release := range versions {
		t.Run(release, func(t *testing.T) {
			s, err := NewWithVersion(release)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"p", "p2"} {
				testutil.Call(t, s, "PUT", "/Patient/"+id, `{"resourceType":"Patient","id":"`+id+`"}`, 201)
			}
			testutil.Call(t, s, "PUT", "/Patient/p", `{"resourceType":"Patient","id":"p","active":true}`, 200)
			for _, tc := range []struct {
				path, kind string
				total      float64
			}{
				{"/Patient/_search", "searchset", 2},
				{"/Patient/_history", "history", 3},
				{"/Patient/p/_history", "history", 2},
				{"/Patient/missing/_history", "history", 0},
			} {
				got := testutil.Call(t, s, "GET", tc.path, "", 200)
				if got["type"] != tc.kind || got["total"] != tc.total {
					t.Errorf("%s: %v", tc.path, got)
				}
			}
			old := testutil.Call(t, s, "GET", "/Patient/p/_history/1", "", 200)
			if old["id"] != "p" || old["active"] != nil {
				t.Fatal(old)
			}
			testutil.Call(t, s, "GET", "/Patient/p/_history/bad", "", 404)
			testutil.Call(t, s, "PUT", "/Patient/p/_history/1", "", 405)
			testutil.Call(t, s, "PATCH", "/Patient/p", "", 405)
			testutil.Call(t, s, "GET", "/Patient/..", "", 400)
		})
	}
}

func TestServeMuxRouting(t *testing.T) {
	s := New()
	testutil.Call(t, s, "PUT", "/Patient/p/", `{"resourceType":"Patient","id":"p"}`, 201)
	testutil.Call(t, s, "GET", "/Patient/p/", "", 200)
	testutil.Call(t, s, "GET", "/Patient%2Fp", "", 200)
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/Patient/./p", 400},
		{"GET", "/Patient//p", 400},
		{"GET", "/Patient/%2e%2e", 400},
		{"GET", "/Patient/$validate", 404},
		{"POST", "/Patient/$validate", 404},
		{"GET", "/Unknown/_history", 404},
		{"HEAD", "/Patient/p", 405},
		{"POST", "/Patient/p", 405},
		{"DELETE", "/Patient", 405},
		{"GET", "/Patient/p/extra", 405},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			body := testutil.Call(t, s, tc.method, tc.path, "", tc.status)
			testutil.FirstIssue(t, body)
		})
	}
}
