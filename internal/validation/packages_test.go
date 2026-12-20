package validation_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nollidnosnhoj/devfhir"
	"github.com/nollidnosnhoj/devfhir/internal/testutil"
)

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for file, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "package/" + file, Mode: 0600, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPackageDependencies(t *testing.T) {
	root := archive(t, map[string]string{
		"package.json": `{"name":"test.ig","version":"1.0.0","fhirVersions":["4.0.1"],"dependencies":{"test.base":"2.0.0"}}`,
		"patient.json": `{"resourceType":"StructureDefinition","type":"Patient","url":"urn:child","version":"1","baseDefinition":"urn:parent|2","differential":{"element":[{"path":"Patient.name","max":"1"},{"path":"Patient.name.family","min":1}]}}`,
	})
	dep := archive(t, map[string]string{
		"package.json":      `{"name":"test.base","version":"2.0.0","dependencies":{"test.ig":"1.0.0"}}`,
		"parent.json":       `{"resourceType":"StructureDefinition","type":"Patient","url":"urn:parent","version":"2","snapshot":{"element":[{"path":"Patient.name","min":1,"max":"*","type":[{"code":"HumanName"}]},{"path":"Patient.gender","min":1,"binding":{"strength":"required","valueSet":"urn:genders|1"}}]}}`,
		"set.json":          `{"resourceType":"ValueSet","url":"urn:genders","version":"1","compose":{"include":[{"system":"urn:codes"}],"exclude":[{"system":"urn:codes","concept":[{"code":"other"}]}]}}`,
		"codes.json":        `{"resourceType":"CodeSystem","url":"urn:codes","content":"complete","concept":[{"code":"male"},{"code":"female"},{"code":"other"}]}`,
		"../../escape.json": `{"resourceType":"ValueSet","url":"urn:escape"}`,
	})
	var count atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		switch r.URL.Path {
		case "/test.ig/1.0.0":
			w.Write(root)
		case "/test.base/2.0.0":
			w.Write(dep)
		default:
			http.NotFound(w, r)
		}
	}))
	defer h.Close()
	cfg := devfhir.PackageConfig{Registry: h.URL, CacheDir: t.TempDir(), Packages: []devfhir.Package{{Name: "test.ig", Version: "1.0.0"}}}
	defaults := map[string][]string{"Patient": {"urn:child|1"}}
	for _, offline := range []bool{false, true} {
		cfg.Offline = offline
		s := devfhir.New()
		if err := s.LoadValidation(nil, defaults, cfg); err != nil {
			t.Fatal(err)
		}
		s.ValidationMode = devfhir.ValidationStrict
		testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient","name":[{"family":"Test"}],"gender":"female"}`, 201)
		for _, invalid := range []string{`"gender":"male"`, `"name":[{}],"gender":"male"`, `"name":{"family":"Test"},"gender":"male"`, `"name":[{"family":"Test"},{"family":"B"}],"gender":"male"`, `"name":[{"family":"Test"}],"gender":"other"`} {
			testutil.Call(t, s, "POST", "/Patient", `{"resourceType":"Patient",`+invalid+`}`, 422)
		}
		if count.Load() != 2 {
			t.Fatal(count.Load())
		}
	}
	// Concurrent first use via meta.profile must share an immutable compiled profile.
	lazy := devfhir.New()
	if err := lazy.LoadValidation(nil, nil, cfg); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			issues, err := lazy.Validator.Validate(context.Background(), devfhir.Resource{"resourceType": "Patient"}, []string{"urn:child"})
			if err != nil || len(issues) != 2 {
				t.Errorf("lazy profile: %v %v", issues, err)
			}
		}()
	}
	wg.Wait()
	s, _ := devfhir.NewWithVersion("R5")
	if s.LoadValidation(nil, defaults, cfg) == nil {
		t.Fatal("accepted R4 package")
	}
	cfg.CacheDir = t.TempDir()
	if devfhir.New().LoadValidation(nil, defaults, cfg) == nil || count.Load() != 2 {
		t.Fatal("offline cache miss")
	}
}

func TestBadPackage(t *testing.T) {
	bad := archive(t, map[string]string{"package.json": `{"name":"wrong","version":"1.0.0"}`})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(bad) }))
	defer h.Close()
	for _, p := range []devfhir.Package{{Name: "../unsafe", Version: "1.0.0"}, {Name: "safe", Version: "latest"}, {Name: "safe", Version: "1.0.0"}} {
		cfg := devfhir.PackageConfig{Registry: h.URL, CacheDir: t.TempDir(), Packages: []devfhir.Package{p}}
		if err := devfhir.New().LoadValidation(nil, nil, cfg); err == nil {
			t.Fatal(p)
		}
		files, err := os.ReadDir(cfg.CacheDir)
		if err != nil || len(files) != 0 {
			t.Fatalf("bad cache %v %v", files, err)
		}
	}
}

func TestProfileDependencies(t *testing.T) {
	child := `{"resourceType":"StructureDefinition","url":"urn:child","type":"Patient","baseDefinition":"urn:parent","differential":{"element":[{"path":"Patient.active","min":1}]}}`
	parent := `{"resourceType":"StructureDefinition","url":"urn:parent","type":"Patient","baseDefinition":"urn:child","differential":{"element":[{"path":"Patient.name","min":1}]}}`
	for _, dir := range []string{testutil.WriteDefinitions(t, child), testutil.WriteDefinitions(t, child, parent)} {
		if devfhir.New().LoadProfiles([]string{dir}, nil) == nil {
			t.Fatal("accepted missing or circular base")
		}
	}
}
