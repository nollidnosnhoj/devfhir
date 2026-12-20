package devfhir

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

const dynamicProfile = `{"resourceType":"StructureDefinition","id":"test","url":"urn:test","type":"Patient","version":"1","differential":{"element":[
 {"path":"Patient","constraint":[{"key":"test-1","severity":"error","human":"Active patients require names","expression":"active = true implies name.exists()"}]},
 {"path":"Patient.name","constraint":[{"key":"name-1","severity":"error","expression":"family.exists() or given.exists()"},{"key":"name-2","severity":"warning","expression":"%resource.active = true implies family.exists()"}]}
]}}`
const namedPatient = `{"resourceType":"Patient","active":true,"meta":{"profile":["urn:test|1"]},"name":[{"family":"Smith"}]}`

func advancedServer(t *testing.T, opt ValidationOptions) *Server {
	t.Helper()
	s := New()
	if err := s.ConfigureValidation(nil, nil, PackageConfig{}, opt); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	return s
}
func TestDynamicInvariants(t *testing.T) {
	s := advancedServer(t, ValidationOptions{Dynamic: true, FHIRPath: true})
	testutil.Call(t, s, "PUT", "/StructureDefinition/test", dynamicProfile, 201)
	testutil.Call(t, s, "POST", "/Patient", namedPatient, 201)
	for _, tt := range []struct{ body, path, severity string }{
		{strings.Replace(namedPatient, `,"name":[{"family":"Smith"}]`, "", 1), "Patient", "error"},
		{strings.Replace(namedPatient, `{"family":"Smith"}`, `{"family":"Smith"},{}`, 1), "Patient.name[1]", "error"},
		{strings.Replace(namedPatient, `"family":"Smith"`, `"given":["Alex"]`, 1), "Patient.name[0]", "warning"},
	} {
		b := testutil.Call(t, s, "POST", "/Patient/$validate", tt.body, 200)
		i := testutil.FirstIssue(t, b)
		if i["code"] != "invariant" || i["severity"] != tt.severity || i["expression"].([]any)[0] != tt.path {
			t.Fatal(b)
		}
		if tt.severity == "error" {
			testutil.Call(t, s, "POST", "/Patient", tt.body, 422)
		} else {
			testutil.Call(t, s, "POST", "/Patient", tt.body, 201)
		}
	}
	testutil.Call(t, s, "PUT", "/StructureDefinition/test", strings.Replace(dynamicProfile, "name.exists()", "name.(", 1), 422)
	testutil.Call(t, s, "POST", "/Patient", namedPatient, 201)
	testutil.Call(t, s, "PUT", "/StructureDefinition/test", strings.Replace(dynamicProfile, "name.exists()", "false", 1), 200)
	testutil.Call(t, s, "POST", "/Patient", namedPatient, 422)
	testutil.Call(t, s, "DELETE", "/StructureDefinition/test", "", 204)
	if testutil.FirstIssue(t, testutil.Call(t, s, "POST", "/Patient", namedPatient, 422))["code"] != "not-found" {
		t.Fatal("stale profile")
	}
}

func TestRegistryTransaction(t *testing.T) {
	s := advancedServer(t, ValidationOptions{Dynamic: true, FHIRPath: true})
	bundle := `{"resourceType":"Bundle","type":"transaction","entry":[{"request":{"method":"PUT","url":"StructureDefinition/test"},"resource":` + dynamicProfile + `},{"request":{"method":"POST","url":"Patient"},"resource":` + namedPatient + `}]}`
	bad := strings.Replace(bundle, `"family":"Smith"`, `"prefix":["Dr"]`, 1)
	if testutil.FirstIssue(t, testutil.Call(t, s, "POST", "/", bad, 422))["code"] != "invariant" {
		t.Fatal("staged profile unavailable")
	}
	testutil.Call(t, s, "GET", "/StructureDefinition/test", "", 404)
	testutil.Call(t, s, "POST", "/Patient", namedPatient, 422)
	testutil.Call(t, s, "POST", "/", bundle, 200)
	testutil.Call(t, s, "POST", "/Patient", namedPatient, 201)
}

func TestExternalValidation(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body Resource
		if r.Method != "POST" || r.URL.Path != "/fhir/Patient/$validate" || json.NewDecoder(r.Body).Decode(&body) != nil || body["resourceType"] != "Patient" {
			t.Error("invalid request")
		}
		switch r.URL.Query().Get("profile") {
		case "urn:test|1":
			fmt.Fprint(w, `{"resourceType":"OperationOutcome","issue":[{"severity":"error","code":"invariant","diagnostics":"external"}]}`)
		case "":
			fmt.Fprint(w, `{"resourceType":"OperationOutcome","issue":[{"severity":"information","code":"informational"}]}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer h.Close()
	s := advancedServer(t, ValidationOptions{External: h.URL + "/fhir/"})
	if testutil.FirstIssue(t, testutil.Call(t, s, "POST", "/Patient", namedPatient, 422))["diagnostics"] != "external" {
		t.Fatal("remote finding lost")
	}
	testutil.Call(t, s, "POST", "/Patient", goodPatient, 201)
	testutil.Call(t, s, "POST", "/Patient/$validate?profile=bad", goodPatient, 500)
}

func TestRemoteTerminology(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			ResourceType string
			Parameter    []Resource
		}
		if r.URL.Path != "/ValueSet/$validate-code" || json.NewDecoder(r.Body).Decode(&p) != nil || p.ResourceType != "Parameters" || len(p.Parameter) != 3 || p.Parameter[0]["valueUri"] != "urn:codes" || p.Parameter[2]["valueString"] != "1" {
			t.Error("invalid Parameters")
			return
		}
		code := p.Parameter[1]["valueCode"]
		if code == "down" {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"resourceType":"Parameters","parameter":[{"name":"result","valueBoolean":%t}]}`, code == "yes")
	}))
	defer h.Close()
	s := advancedServer(t, ValidationOptions{Dynamic: true, Terminology: h.URL})
	sd := `{"resourceType":"StructureDefinition","id":"test","url":"urn:test","type":"Patient","differential":{"element":[{"path":"Patient.gender","binding":{"strength":"required","valueSet":"urn:codes|1"}}]}}`
	testutil.Call(t, s, "PUT", "/StructureDefinition/test", sd, 201)
	submit := func(code string, status int) {
		t.Helper()
		testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient","meta":{"profile":["urn:test"]},"gender":"`+code+`"}`, status)
	}
	submit("yes", 201)
	submit("no", 422)
	submit("down", 500)
	testutil.Call(t, s, "PUT", "/ValueSet/codes", `{"resourceType":"ValueSet","url":"urn:codes","version":"1","id":"codes","compose":{"include":[{"system":"urn:s","concept":[{"code":"down"}]}]}}`, 201)
	submit("down", 201)
	submit("yes", 422)
	testutil.Call(t, s, "DELETE", "/ValueSet/codes", "", 204)
	submit("down", 500)
}

func TestInheritedInvariants(t *testing.T) {
	dir := testutil.WriteDefinitions(t, dynamicProfile, `{"resourceType":"StructureDefinition","url":"urn:child","type":"Patient","baseDefinition":"urn:test","differential":{"element":[{"path":"Patient","constraint":[{"key":"child","expression":"gender.exists()","severity":"error"}]}]}}`)
	for v := range versions {
		s, err := NewWithVersion(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.ConfigureValidation([]string{dir}, map[string][]string{"Patient": {"urn:child"}}, PackageConfig{}, ValidationOptions{FHIRPath: true}); err != nil {
			t.Fatal(err)
		}
		s.ValidationMode = ValidationStrict
		b := testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient","active":true}`, 422)
		if len(b["issue"].([]any)) != 2 {
			t.Fatal(b)
		}
	}
}
