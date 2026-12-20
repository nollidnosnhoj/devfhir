package validation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ValidationOptions controls optional validation features. URLs are trusted FHIR base URLs.
type ValidationOptions struct {
	SupportedProfiles []string `yaml:"supportedProfiles"`
	FHIRPath          bool     `yaml:"fhirPath"`
	Dynamic           bool     `yaml:"dynamic"`
	External          string   `yaml:"externalValidator"`
	Terminology       string   `yaml:"terminologyServer"`
}

type service struct {
	base   string
	client *http.Client
}

func newService(base string, client *http.Client) (*service, error) {
	if base == "" {
		return nil, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("expected HTTP(S) FHIR base URL")
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &service{strings.TrimRight(base, "/"), &c}, nil
}

func (s *service) post(ctx context.Context, path string, body Resource, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/fhir+json")
	req.Header.Set("Accept", "application/fhir+json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("FHIR service: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("FHIR service returned %s", resp.Status)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil || len(data) > 4<<20 || json.Unmarshal(data, result) != nil {
		return fmt.Errorf("invalid FHIR service response")
	}
	return nil
}

func (s *service) Validate(ctx context.Context, body Resource, profiles []string) ([]Issue, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var issues []Issue
	if len(profiles) == 0 {
		profiles = []string{""}
	}
	for _, p := range profiles {
		path := "/" + stringField(body, "resourceType") + "/$validate"
		if p != "" {
			path += "?profile=" + url.QueryEscape(p)
		}
		var result struct {
			ResourceType string
			Issue        []Issue
		}
		if err := s.post(ctx, path, body, &result); err != nil {
			return nil, err
		}
		if result.ResourceType != "OperationOutcome" || len(result.Issue) == 0 {
			return nil, fmt.Errorf("expected OperationOutcome with issues")
		}
		for _, i := range result.Issue {
			switch i.Severity {
			case "fatal", "error", "warning", "information", "success":
			default:
				return nil, fmt.Errorf("invalid validation severity")
			}
			if i.Code == "" {
				return nil, fmt.Errorf("missing validation issue code")
			}
			issues = append(issues, i)
		}
	}
	return issues, nil
}

func (s *service) validateCode(ctx context.Context, canonical string, val any) (bool, error) {
	param := Resource{}
	switch x := val.(type) {
	case string:
		param["name"] = "code"
		param["valueCode"] = x
	case Resource:
		if x["coding"] != nil || x["text"] != nil {
			param["name"] = "codeableConcept"
			param["valueCodeableConcept"] = x
		} else {
			param["name"] = "coding"
			param["valueCoding"] = x
		}
	default:
		return false, nil
	}
	u, version, _ := strings.Cut(canonical, "|")
	params := []Resource{{"name": "url", "valueUri": u}, param}
	if version != "" {
		params = append(params, Resource{"name": "valueSetVersion", "valueString": version})
	}
	var result struct {
		ResourceType string
		Parameter    []struct {
			Name         string
			ValueBoolean *bool
		}
	}
	if err := s.post(ctx, "/ValueSet/$validate-code", Resource{"resourceType": "Parameters", "parameter": params}, &result); err != nil {
		return false, err
	}
	if result.ResourceType == "Parameters" {
		for _, p := range result.Parameter {
			if p.Name == "result" && p.ValueBoolean != nil {
				return *p.ValueBoolean, nil
			}
		}
	}
	return false, fmt.Errorf("expected Parameters with a boolean result")
}
