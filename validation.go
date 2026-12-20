package devfhir

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/go-memdb"
)

// Validator implementations must be safe for concurrent calls and treat the resource as read-only.
type Validator interface {
	Validate(context.Context, Resource, []string) ([]Issue, error)
}

// Issue is one OperationOutcome finding.
type Issue struct {
	Severity    string   `json:"severity"`
	Code        string   `json:"code"`
	Diagnostics string   `json:"diagnostics,omitempty"`
	Expression  []string `json:"expression,omitempty"`
}

type ValidationMode string

const (
	ValidationOff    ValidationMode = "off"
	ValidationManual ValidationMode = "manual"
	ValidationWarn   ValidationMode = "warn"
	ValidationStrict ValidationMode = "strict"
)

func problem(code, path, message string) Issue {
	return Issue{"error", code, message, []string{path}}
}

func validationOutcome(issues []Issue) Resource {
	if len(issues) == 0 {
		issues = []Issue{{Severity: "information", Code: "informational", Diagnostics: "No validation issues found"}}
	}
	return Resource{"resourceType": "OperationOutcome", "issue": issues}
}

func (s *Server) validationEnabled() bool {
	return s.ValidationMode != "" && s.ValidationMode != ValidationOff
}

func (s *Server) validate(ctx context.Context, body Resource, explicit []string, tx *memdb.Txn) ([]Issue, error) {
	if s.Validator == nil {
		return nil, fmt.Errorf("validation enabled without a validator")
	}
	typ := body["resourceType"].(string)
	var profiles []string
	var issues []Issue
	seen := map[string]bool{}
	add := func(value any, path string) {
		p, ok := value.(string)
		if !ok || strings.TrimSpace(p) == "" {
			issues = append(issues, problem("invalid", path, "Expected a profile canonical URL"))
			return
		}
		if !seen[p] {
			profiles = append(profiles, p)
			seen[p] = true
		}
	}
	for _, p := range s.Profiles[typ] {
		add(p, typ)
	}
	for _, p := range explicit {
		add(p, "profile")
	}
	if raw, ok := body["meta"]; ok {
		meta, ok := raw.(Resource)
		if !ok {
			issues = append(issues, problem("structure", typ+".meta", "Expected an object"))
		} else if raw, ok := meta["profile"]; ok {
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				issues = append(issues, problem("structure", typ+".meta.profile", "Expected a non-empty array"))
			}
			for _, p := range list {
				add(p, typ+".meta.profile")
			}
		}
	}
	findings, err := s.currentValidator(tx).Validate(ctx, body, profiles)
	return append(issues, findings...), err
}

func (s *Server) validateOperation(w http.ResponseWriter, r *http.Request, typ string) {
	if !s.validationEnabled() {
		fail(w, 404, "Validation is disabled")
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "Use POST for $validate")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) > 1 || len(q) == 1 && !q.Has("profile") {
		fail(w, 400, "Only profile is supported")
		return
	}
	var body Resource
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body["resourceType"] != typ {
		fail(w, 400, "Expected one matching JSON resource")
		return
	}
	issues, err := s.validate(r.Context(), body, q["profile"], nil)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	send(w, 200, validationOutcome(issues))
}

func (s *Server) validateWrite(w http.ResponseWriter, r *http.Request, body Resource, tx *memdb.Txn) (Resource, bool) {
	if !s.validationEnabled() || s.ValidationMode == ValidationManual {
		return nil, true
	}
	issues, err := s.validate(r.Context(), body, nil, tx)
	if err != nil {
		fail(w, 500, err.Error())
		return nil, false
	}
	if len(issues) == 0 {
		return nil, true
	}
	result := validationOutcome(issues)
	for _, i := range issues {
		if s.ValidationMode == ValidationStrict && (i.Severity == "error" || i.Severity == "fatal") {
			send(w, 422, result)
			return nil, false
		}
	}
	w.Header().Set("X-Validation-Issues", fmt.Sprint(len(issues)))
	return result, true
}
