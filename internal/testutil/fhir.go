// Package testutil provides HTTP and fixture helpers for devfhir tests.
package testutil

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type Resource = map[string]any

func Call(t *testing.T, s http.Handler, method, path, body string, status int, headers ...string) Resource {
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

func FirstIssue(t *testing.T, body Resource) Resource {
	t.Helper()
	if body["resourceType"] != "OperationOutcome" {
		t.Fatal(body)
	}
	return body["issue"].([]any)[0].(Resource)
}

func WriteDefinitions(t *testing.T, items ...string) string {
	t.Helper()
	dir := t.TempDir()
	for i, item := range items {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", i)), []byte(item), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
