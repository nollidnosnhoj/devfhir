package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigure(t *testing.T) {
	for _, key := range []string{"FHIR_VERSION", "DEVFHIR_HOST"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yaml")
	if err := os.WriteFile(path, []byte(`server:
  fhirVersion: stu3
  port: 8090
queries:
  active-patients:
    type: Patient
    params:
      active: "true"
    rename:
      surname: family
`), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(version, addr string, args ...string) {
		t.Helper()
		s, got, err := configure(args)
		if err != nil {
			t.Fatal(err)
		}
		if s.Version() != version || got != addr {
			t.Fatalf("got %s at %s", s.Version(), got)
		}
		if len(args) > 0 {
			q := s.ConfiguredQueries["active-patients"]
			if q.Type != "Patient" || q.Params["active"] != "true" || q.Rename["surname"] != "family" {
				t.Fatalf("unexpected query: %+v", q)
			}
		}
	}
	check("R4", "127.0.0.1:8080")
	check("STU3", "127.0.0.1:8090", "-config", path)
	t.Setenv("FHIR_VERSION", "r5")
	t.Setenv("DEVFHIR_HOST", "0.0.0.0")
	check("R5", "0.0.0.0:8090", "-config", path)
	check("R4", ":9000", "-config", path, "-fhir-version", "R4", "-addr", ":9000")
	for _, args := range [][]string{{"-fhir-version", "R6"}, {"-fhir-version", ""}, {"-config", path + ".missing"}} {
		if _, _, err := configure(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestConfigureValidation(t *testing.T) {
	t.Setenv("FHIR_VERSION", "R4")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../examples/profiles/patient.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles", "p.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "server.yaml")
	for _, mode := range []string{"off", "manual", "warn", "strict", "typo"} {
		cfg := "validation:\n  mode: " + mode + "\n  directories: [profiles]\n  profiles:\n    Patient: [https://example.org/StructureDefinition/test-patient]\n"
		if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		s, _, err := configure([]string{"-config", path})
		if mode == "typo" {
			if err == nil {
				t.Fatal("accepted unknown mode")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if (s.Validator == nil) != (mode == "off") || mode != "off" && string(s.ValidationMode) != mode {
			t.Fatal(mode)
		}
	}
}

func TestPackageSettings(t *testing.T) {
	t.Setenv("FHIR_VERSION", "R4")
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yaml")
	cfg := `validation:
  mode: manual
  offline: true
  registry: https://example.invalid
  cacheDir: cache
  packages:
    - name: example.ig
      version: "1.0.0"
`
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := configure([]string{"-config", path})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), filepath.Join(dir, "cache", "example.ig#1.0.0")) {
		t.Fatal(err)
	}
}

func TestRejectQueryEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(`queries:
  remote-patients:
    type: Patient
    endpoint: http://127.0.0.1/Patient
`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := configure([]string{"-config", path}); err == nil || !strings.Contains(err.Error(), "endpoint") {
		t.Fatalf("expected endpoint error, got %v", err)
	}
}
