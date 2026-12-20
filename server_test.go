package devfhir

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func call(t *testing.T, s *Server, method, path, body string, status int, headers ...string) Resource {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: %d %.300s", method, path, w.Code, w.Body.String())
	}
	var b Resource
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
	}
	return b
}
func TestReleases(t *testing.T) {
	for v, version := range versions {
		s, err := NewWithVersion(v)
		if err != nil {
			t.Fatal(err)
		}
		base := "/"
		if call(t, s, "GET", base+"metadata", "", 200)["fhirVersion"] != version {
			t.Fatal(v)
		}
		patient := base + "Patient"
		if call(t, s, "GET", patient, "", 200)["total"] != float64(0) {
			t.Fatal("release leak")
		}
		body := `{"resourceType":"Patient","id":"p","name":[{"family":"Smith","given":["Alex"]}],"active":true,"birthDate":"1995-02-01","identifier":[{"system":"urn:mrn","value":"123"}]}`
		call(t, s, "PUT", patient+"/p", body, 201)
		call(t, s, "PUT", patient+"/p", body, 412, "If-Match", `W/"8"`)
		call(t, s, "PUT", patient+"/p", body, 200, "If-Match", `W/"1"`)
		call(t, s, "POST", base+"Observation", `{"resourceType":"Observation","status":"final","code":{"coding":[{"system":"urn:test","code":"a"}]},"subject":{"reference":"Patient/p"},"effectiveDateTime":"2024-03-02T00:00:00Z","valueQuantity":{"value":10,"unit":"mg"}}`, 201)
		for _, path := range []string{"Patient?name=al&family:contains=mit&birthdate=ge1990&identifier=urn:mrn%7C123&active=true&_revinclude=Observation:subject", "Observation?patient=p&code=a,b&date=2024&value-quantity=gt9&_include=Observation:subject"} {
			b := call(t, s, "GET", base+path, "", 200)
			if b["total"] != float64(1) || len(b["entry"].([]any)) != 2 {
				t.Fatalf("%s %v", v, b)
			}
		}
		call(t, s, "DELETE", patient+"/p", "", 204)
		call(t, s, "GET", patient+"/p", "", 410)
		call(t, s, "GET", patient+"/p/_history/1", "", 200)
		if call(t, s, "GET", patient+"/p/_history", "", 200)["total"] != float64(3) {
			t.Fatal("history")
		}
	}
}
func TestNamed(t *testing.T) {
	s := New()
	s.ConfiguredQueries["active"] = Query{Type: "Patient", Params: map[string]string{"active": "true"}, Rename: map[string]string{"surname": "family"}}
	s.Queries["custom"] = func(ctx context.Context, db *DB, typ string, q url.Values) ([]Resource, error) {
		return db.Search(typ, url.Values{"family": {q.Get("surname")}, "active": {"true"}})
	}
	for _, val := range []string{"false", "true"} {
		call(t, s, "POST", "/Patient", `{"resourceType":"Patient","name":[{"family":"Lee"}],"active":`+val+"}", 201)
	}
	for _, name := range []string{"active", "custom"} {
		b := call(t, s, "POST", "/Patient/_search", "_query="+name+"&surname=le&active=false", 200, "Content-Type", "application/x-www-form-urlencoded")
		if b["total"] != float64(1) || b["entry"].([]any)[0].(Resource)["resource"].(Resource)["active"] != true {
			t.Fatal(b)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "/Patient?active=true&family=Lee" {
			t.Error(r.URL)
		}
		send(w, 200, Resource{"resourceType": "Bundle", "type": "searchset", "total": 7})
	}))
	defer upstream.Close()
	cfg := s.ConfiguredQueries["active"]
	cfg.Endpoint = upstream.URL + "/Patient"
	s.ConfiguredQueries["remote"] = cfg
	if call(t, s, "GET", "/Patient?_query=remote&surname=Lee", "", 200)["total"] != float64(7) {
		t.Fatal("proxy")
	}
	for _, q := range []string{"_query=unknown", "_count=-1", "bad=foo", "family:bad=x"} {
		call(t, s, "GET", "/Patient?"+q, "", 400)
	}
	b := call(t, s, "GET", "/Patient?_count=1&_sort=-active", "", 200)
	link := b["link"].([]any)[1].(Resource)["url"].(string)
	page := call(t, s, "GET", link, "", 200)
	if page["entry"].([]any)[0].(Resource)["fullUrl"] == b["entry"].([]any)[0].(Resource)["fullUrl"] {
		t.Fatal("paging")
	}
}

func TestBundles(t *testing.T) {
	s := New()
	input := `{"resourceType":"Bundle","type":"transaction","entry":[
 {"request":{"method":"PUT","url":"Patient/p"},"resource":{"resourceType":"Patient","id":"p"}},
 {"request":{"method":"GET","url":"Patient/missing"}}]}`
	call(t, s, "POST", "/", input, 404)
	call(t, s, "GET", "/Patient/p", "", 404)
	call(t, s, "POST", "/", strings.Replace(input, "transaction", "batch", 1), 200)
	call(t, s, "GET", "/Patient/p", "", 200)
	b := call(t, s, "POST", "/", `{"resourceType":"Bundle","type":"transaction","entry":[
 {"request":{"method":"POST","url":"Observation"},"resource":{"resourceType":"Observation","subject":{"reference":"urn:uuid:patient"}}},
 {"fullUrl":"urn:uuid:patient","request":{"method":"POST","url":"Patient"},"resource":{"resourceType":"Patient"}}]}`, 200)
	entries := b["entry"].([]any)
	if entries[0].(Resource)["resource"].(Resource)["subject"].(Resource)["reference"] != "Patient/"+entries[1].(Resource)["resource"].(Resource)["id"].(string) {
		t.Fatal(b)
	}
}

func TestReleaseCatalogs(t *testing.T) {
	unique := map[string]string{"STU3": "BodySite", "R4": "CatalogEntry", "R5": "ActorDefinition"}
	servers := map[string]*Server{}
	for v := range unique {
		s, err := NewWithVersion(strings.ToLower(v))
		if err != nil {
			t.Fatal(err)
		}
		servers[v] = s
	}
	for v, s := range servers {
		for other, typ := range unique {
			status := 404
			if other == v {
				status = 200
			}
			call(t, s, "GET", "/"+typ, "", status)
			call(t, s, "GET", "/"+strings.ToLower(other)+"/Patient", "", 404)
		}
		s.Queries["check"] = func(ctx context.Context, db *DB, typ string, q url.Values) ([]Resource, error) {
			if db.Version() != v {
				t.Fatalf("expected %s, got %s", v, db.Version())
			}
			return db.Search(typ, nil)
		}
		path := "/Patient/p"
		r := httptest.NewRequest("PUT", path, strings.NewReader(`{"resourceType":"Patient","id":"p"}`))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 201 || w.Header().Get("Location") != "http://example.com/Patient/p/_history/1" {
			t.Fatal(w.Code, w.Header())
		}
		for _, url := range []string{"/Patient?_query=check", "/Patient/_history"} {
			b := call(t, s, "GET", url, "", 200)
			if b["entry"].([]any)[0].(Resource)["fullUrl"] != "http://example.com/Patient/p" {
				t.Fatal(b)
			}
		}
	}
}
