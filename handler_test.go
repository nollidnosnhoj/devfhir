package devfhir

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func TestHandlerResults(t *testing.T) {
	s := New()
	for _, id := range []string{"a", "b", "c"} {
		testutil.Call(t, s, "PUT", "/Patient/"+id, `{"resourceType":"Patient","id":"`+id+`","name":[{"family":"Lee"}]}`, 201)
	}
	testutil.Call(t, s, "DELETE", "/Patient/c", "", 204)
	testutil.Call(t, s, "POST", "/r5/Patient", `{"resourceType":"Patient"}`, 404)
	testutil.Call(t, s, "PUT", "/Organization/o", `{"resourceType":"Organization","id":"o","name":"Clinic"}`, 201)
	s.Queries["clinic"] = func(ctx context.Context, db *DB, typ string, q url.Values) ([]Resource, error) {
		if db.Version() != "R4" || typ != "Patient" || q.Has("_query") || q.Get("custom") != "o" {
			t.Fatal(db.Version(), typ, q)
		}
		org, ok := db.Get("Organization", q.Get("custom"))
		if !ok {
			t.Fatal("missing organization")
		}
		if _, ok := db.Get(typ, "c"); ok {
			t.Fatal("found deleted record")
		}
		if _, err := db.Search(typ, url.Values{"unknown": {"x"}}); err == nil {
			t.Fatal("accepted invalid filter")
		}
		q.Del("custom")
		patients := db.All(typ)
		for _, p := range patients {
			p["name"].([]any)[0].(Resource)["family"] = org["name"]
		}
		return patients, nil
	}
	path := "/Patient?_query=clinic&custom=o&_count=1&_sort=-_id"
	for i, id := range []string{"b", "a"} {
		b := testutil.Call(t, s, "GET", path, "", 200)
		if b["total"] != float64(2) {
			t.Fatal(b)
		}
		p := b["entry"].([]any)[0].(Resource)["resource"].(Resource)
		if p["id"] != id || p["name"].([]any)[0].(Resource)["family"] != "Clinic" {
			t.Fatal(p)
		}
		if i == 0 {
			path = b["link"].([]any)[1].(Resource)["url"].(string)
		}
	}
	if testutil.Call(t, s, "GET", "/Patient?family=Lee", "", 200)["total"] != float64(2) {
		t.Fatal("handler modified stored data")
	}
}

func TestHandlerErrors(t *testing.T) {
	s := New()
	s.Queries["bad"] = func(ctx context.Context, db *DB, typ string, q url.Values) ([]Resource, error) {
		if q.Has("invalid") {
			return []Resource{{"resourceType": typ}}, nil
		}
		return nil, errors.New("missing parameter")
	}
	for path, status := range map[string]int{"/Patient?_query=bad": 400, "/Patient?_query=bad&invalid=true": 500} {
		if testutil.Call(t, s, "GET", path, "", status)["resourceType"] != "OperationOutcome" {
			t.Fatal(path)
		}
	}
}

func TestParamHandler(t *testing.T) {
	for _, version := range []string{"STU3", "R4", "R5"} {
		t.Run(version, func(t *testing.T) {
			s, err := NewWithVersion(version)
			if err != nil {
				t.Fatal(err)
			}
			for id, active := range map[string]string{"a": "true", "b": "true", "c": "false"} {
				testutil.Call(t, s, "PUT", "/Patient/"+id, `{"resourceType":"Patient","id":"`+id+`","active":`+active+`}`, 201)
			}
			s.ParamQueries["status"] = func(ctx context.Context, typ string, q url.Values) (url.Values, error) {
				if typ != "Patient" || q.Has("_query") {
					t.Fatal(typ, q)
				}
				if !q.Has("enabled") {
					return nil, errors.New("missing enabled")
				}
				q.Set("active", q.Get("enabled"))
				q.Del("enabled")
				q.Set("_sort", "-_id")
				return q, nil
			}
			path := "/Patient?_query=status&enabled=true&_count=1"
			for i, id := range []string{"b", "a"} {
				b := testutil.Call(t, s, "GET", path, "", 200)
				if b["total"] != float64(2) || b["entry"].([]any)[0].(Resource)["resource"].(Resource)["id"] != id {
					t.Fatal(b)
				}
				if i == 0 {
					path = b["link"].([]any)[1].(Resource)["url"].(string)
					next, err := url.Parse(path)
					if err != nil || next.Query().Has("_query") || next.Query().Get("active") != "true" {
						t.Fatal(path)
					}
				}
			}
			for _, suffix := range []string{"", "&enabled=true&unknown=x", "&enabled=true&_count=-1"} {
				testutil.Call(t, s, "GET", "/Patient?_query=status"+suffix, "", 400)
			}
		})
	}
}
