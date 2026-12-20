package main

import (
	"os"
	"path/filepath"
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
	if err := os.WriteFile(path, []byte("server:\n  fhirVersion: stu3\n  port: 8090\n  queries: ../../queries.json\n"), 0600); err != nil {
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
		if len(args) > 0 && s.ConfiguredQueries["active-patients"].Type != "Patient" {
			t.Fatal("missing queries")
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
