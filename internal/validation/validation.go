// Package validation compiles and evaluates FHIR profiles independently of storage and HTTP routing.
package validation

import "context"

type Resource = map[string]any

// Release describes the resource types supported by the selected FHIR catalog.
type Release struct {
	Name        string
	Version     string
	HasResource func(string) bool
}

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

// Problem creates an error finding for a resource path.
func Problem(code, path, message string) Issue {
	return Issue{"error", code, message, []string{path}}
}
