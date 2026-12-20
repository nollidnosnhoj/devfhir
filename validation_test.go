package devfhir

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

const patientProfile = "https://example.org/StructureDefinition/test-patient"
const goodPatient = `{"resourceType":"Patient","id":"p","active":true,"name":[{"family":"Smith"}]}`
const badPatient = `{"resourceType":"Patient","id":"p","active":false,"name":[{"family":"Smith"},{}]}`

func profileServer(t *testing.T, version string, mode ValidationMode) *Server {
	t.Helper()
	s, err := NewWithVersion(version)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LoadProfiles([]string{"examples/profiles"}, map[string][]string{"Patient": {patientProfile}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = mode
	return s
}
func TestManualValidation(t *testing.T) {
	for v := range versions {
		t.Run(v, func(t *testing.T) {
			s := profileServer(t, v, ValidationOff)
			path := "/Patient/$validate"
			testutil.Call(t, s, "POST", path, badPatient, 404)
			s.ValidationMode = ValidationManual
			testutil.Call(t, s, "GET", path, "", 405)
			testutil.Call(t, s, "POST", path, "{}", 400)
			testutil.Call(t, s, "POST", path+"?mode=create", goodPatient, 400)
			testutil.Call(t, s, "POST", path, goodPatient+"{}", 400)
			b := testutil.Call(t, s, "POST", path, badPatient, 200)
			issues := b["issue"].([]any)
			if len(issues) != 2 || testutil.FirstIssue(t, b)["code"] != "value" || issues[1].(Resource)["expression"].([]any)[0] != "Patient.name[1].family" {
				t.Fatal(b)
			}
			if testutil.FirstIssue(t, testutil.Call(t, s, "POST", path, goodPatient, 200))["severity"] != "information" {
				t.Fatal("unexpected issue")
			}
			if testutil.Call(t, s, "GET", "/Patient", "", 200)["total"] != float64(0) {
				t.Fatal("validation persisted resource")
			}
			testutil.Call(t, s, "PUT", "/Patient/p", badPatient, 201)
			s.Profiles = nil
			if testutil.FirstIssue(t, testutil.Call(t, s, "POST", path, badPatient, 200))["code"] != "incomplete" {
				t.Fatal("missing profile warning")
			}
			if testutil.FirstIssue(t, testutil.Call(t, s, "POST", path+"?profile="+patientProfile+"%7C1.0.0", badPatient, 200))["code"] != "value" {
				t.Fatal("versioned profile")
			}
			if testutil.FirstIssue(t, testutil.Call(t, s, "POST", path+"?profile=unknown", goodPatient, 200))["code"] != "not-found" {
				t.Fatal("unknown profile")
			}
			s.ValidationMode = ValidationStrict
			for _, p := range []string{`["` + patientProfile + `"]`, `["unknown"]`, `"invalid"`, `[null]`} {
				testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient","meta":{"profile":`+p+`}}`, 422)
			}
		})
	}
}

func TestValidationWrites(t *testing.T) {
	s := profileServer(t, "R4", ValidationStrict)
	testutil.Call(t, s, "POST", "/Patient", badPatient, 422)
	testutil.Call(t, s, "PUT", "/Patient/p", goodPatient, 201)
	testutil.Call(t, s, "PUT", "/Patient/p", badPatient, 422)
	if testutil.Call(t, s, "GET", "/Patient/p", "", 200)["active"] != true {
		t.Fatal("stored invalid update")
	}
	testutil.Call(t, s, "GET", "/Patient/p/_history/2", "", 404)
	s.ValidationMode = ValidationWarn
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("PUT", "/Patient/p", strings.NewReader(badPatient)))
	if w.Code != 200 || w.Header().Get("X-Validation-Issues") != "2" {
		t.Fatal(w)
	}
	if testutil.Call(t, s, "GET", "/Patient/p", "", 200)["active"] != false {
		t.Fatal("warn blocked update")
	}
	testutil.FirstIssue(t, testutil.Call(t, s, "POST", "/Patient", badPatient, 201, "Prefer", "return=OperationOutcome"))
}

func TestValidationBundles(t *testing.T) {
	s := profileServer(t, "R5", ValidationStrict)
	bundle := `{"resourceType":"Bundle","type":"transaction","entry":[{"request":{"method":"PUT","url":"Patient/p"},"resource":` + goodPatient + `},{"request":{"method":"POST","url":"Patient"},"resource":` + badPatient + `}]}`
	testutil.Call(t, s, "POST", "/", bundle, 422)
	testutil.Call(t, s, "GET", "/Patient/p", "", 404)
	batch := strings.Replace(bundle, "transaction", "batch", 1)
	for _, mode := range []ValidationMode{ValidationStrict, ValidationWarn} {
		s.ValidationMode = mode
		b := testutil.Call(t, s, "POST", "/", batch, 200)
		response := b["entry"].([]any)[1].(Resource)["response"].(Resource)
		testutil.FirstIssue(t, response["outcome"].(Resource))
		if (mode == ValidationStrict) != strings.HasPrefix(response["status"].(string), "422") {
			t.Fatal(b)
		}
		testutil.Call(t, s, "GET", "/Patient/p", "", 200)
	}
}

type testValidator func(context.Context, Resource, []string) ([]Issue, error)

func (f testValidator) Validate(ctx context.Context, r Resource, p []string) ([]Issue, error) {
	return f(ctx, r, p)
}
func TestCustomValidator(t *testing.T) {
	s := New()
	s.ValidationMode = ValidationStrict
	s.Profiles["Patient"] = []string{"default"}
	s.Validator = testValidator(func(ctx context.Context, r Resource, p []string) ([]Issue, error) {
		if strings.Join(p, ",") != "default,explicit,claimed" {
			t.Fatal(p)
		}
		return nil, errors.New("unavailable")
	})
	testutil.Call(t, s, "POST", "/Patient/$validate?profile=explicit", `{"resourceType":"Patient","meta":{"profile":["default","claimed"]}}`, 500)
	s.Validator = testValidator(func(context.Context, Resource, []string) ([]Issue, error) {
		return []Issue{{Severity: "warning", Code: "incomplete"}}, nil
	})
	testutil.Call(t, s, "POST", "/Patient", badPatient, 201)
}

func TestSnapshotRules(t *testing.T) {
	s := New()
	sd := `{"resourceType":"StructureDefinition","type":"Observation","url":"urn:test","fhirVersion":"4.0.1","snapshot":{"element":[
 {"path":"Observation.value[x]","min":1,"max":"1","type":[{"code":"string"},{"code":"integer"}]},
 {"path":"Observation.identifier","base":{"max":"*"},"max":"1","type":[{"code":"Identifier"}]},
 {"path":"Observation.status","fixedCode":"final"},
 {"path":"Observation.note","max":"0"}]}}`
	if err := s.LoadProfiles([]string{testutil.WriteDefinitions(t, sd)}, map[string][]string{"Observation": {"urn:test"}}); err != nil {
		t.Fatal(err)
	}
	s.ValidationMode = ValidationStrict
	for _, extra := range []string{`"valueString":1`, `"valueInteger":1.2`, `"valueInteger":true`, `"valueInteger":2,"valueString":"a"`, `"valueString":"a","identifier":[{},{}]`, `"valueString":"a","identifier":{}`, `"valueString":"a","note":[{}]`, `"valueInteger":3,"status":"draft"`} {
		testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation",`+extra+`}`, 422)
	}
	testutil.Call(t, s, "POST", "/Observation", `{"resourceType":"Observation","valueInteger":1,"identifier":[{}],"status":"final"}`, 201)
	for _, invalid := range []string{sd, strings.Replace(sd, "4.0.1", "5.0.0", 1), strings.Replace(sd, "Observation.note", "Patient.note", 1), `{}`} {
		files := []string{invalid}
		if invalid == sd {
			files = append(files, sd)
		}
		if err := New().LoadProfiles([]string{testutil.WriteDefinitions(t, files...)}, nil); err == nil {
			t.Fatal("accepted invalid profile")
		}
	}
}
