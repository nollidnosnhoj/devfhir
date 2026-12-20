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
	"github.com/nollidnosnhoj/devfhir/internal/validation"
)

// Validator implementations must be safe for concurrent calls and treat the resource as read-only.
type Validator interface {
	Validate(context.Context, Resource, []string) ([]Issue, error)
}

// Issue is one OperationOutcome finding.
type Issue = validation.Issue

// Package identifies a pinned FHIR package.
type Package = validation.Package

// PackageConfig selects package sources and caching behavior.
type PackageConfig = validation.PackageConfig

// ValidationOptions enables optional validation features.
type ValidationOptions = validation.ValidationOptions

type ValidationMode string

const (
	ValidationOff    ValidationMode = "off"
	ValidationManual ValidationMode = "manual"
	ValidationWarn   ValidationMode = "warn"
	ValidationStrict ValidationMode = "strict"
)

// LoadProfiles loads local definitions and verifies the default profiles.
func (s *Server) LoadProfiles(dirs []string, defaults map[string][]string) error {
	return s.LoadValidation(dirs, defaults, PackageConfig{})
}

// LoadValidation installs a complete validation registry before the server starts.
func (s *Server) LoadValidation(dirs []string, defaults map[string][]string, cfg PackageConfig) error {
	return s.ConfigureValidation(dirs, defaults, cfg, ValidationOptions{})
}

// ConfigureValidation prepares the validator before serving requests.
func (s *Server) ConfigureValidation(dirs []string, defaults map[string][]string, cfg PackageConfig, opts ValidationOptions) error {
	c := s.catalog
	release := validation.Release{
		Name:        c.version,
		Version:     versions[c.version],
		HasResource: func(typ string) bool { return c.resources[typ] != nil },
	}
	validator, err := validation.New(release, s.Client, dirs, defaults, cfg, opts)
	if err != nil {
		return err
	}
	s.Validator = validator
	s.Profiles = defaults
	s.supportedProfiles = opts.SupportedProfiles
	s.dynamic = opts.Dynamic
	return nil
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
			issues = append(issues, validation.Problem("invalid", path, "Expected a profile canonical URL"))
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
			issues = append(issues, validation.Problem("structure", typ+".meta", "Expected an object"))
		} else if raw, ok := meta["profile"]; ok {
			list, ok := raw.([]any)
			if !ok || len(list) == 0 {
				issues = append(issues, validation.Problem("structure", typ+".meta.profile", "Expected a non-empty array"))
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
