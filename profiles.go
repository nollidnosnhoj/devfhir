package devfhir

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type profile struct {
	typ   string
	rules []elementRule
}
type elementRule struct {
	path     []string
	min, max int
	repeated *bool
	types    []string
	fixed    any
}
type localValidator map[string]*profile

// LoadProfiles reads local JSON StructureDefinitions and checks configured defaults.
// Call before serving requests. Directories are scanned once, non-recursively.
func (s *Server) LoadProfiles(dirs []string, defaults map[string][]string) error {
	v := localValidator{}
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.IsDir() || !strings.EqualFold(filepath.Ext(f.Name()), ".json") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err = v.load(data, s.catalog); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	}
	if len(v) == 0 {
		return fmt.Errorf("no JSON StructureDefinitions found in validation directories")
	}
	for typ, urls := range defaults {
		for _, u := range urls {
			if p := v[u]; p == nil || p.typ != typ {
				return fmt.Errorf("no matching %s profile %q", typ, u)
			}
		}
	}
	s.Validator = v
	s.Profiles = defaults
	return nil
}

func (v localValidator) load(data []byte, c *catalog) error {
	type elements struct{ Element []json.RawMessage }
	var sd struct {
		ResourceType, URL, Version, Type, FHIRVersion string
		Snapshot, Differential                        elements
	}
	if err := json.Unmarshal(data, &sd); err != nil {
		return err
	}
	if sd.ResourceType != "StructureDefinition" || sd.URL == "" || c.resources[sd.Type] == nil {
		return fmt.Errorf("expected a StructureDefinition with url and a supported resource type")
	}
	if sd.FHIRVersion != "" && sd.FHIRVersion != versions[c.version] {
		return fmt.Errorf("FHIR %s does not match %s", sd.FHIRVersion, c.version)
	}
	if v[sd.URL] != nil {
		return fmt.Errorf("duplicate profile %s", sd.URL)
	}
	entries := sd.Snapshot.Element
	if len(entries) == 0 {
		entries = sd.Differential.Element
	}
	p := &profile{typ: sd.Type}
	for _, raw := range entries {
		var e struct {
			Path, Max, SliceName string
			Min                  int
			Base                 struct{ Max string }
			Type                 []struct{ Code string }
			Slicing              json.RawMessage
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.SliceName != "" || e.Slicing != nil {
			return fmt.Errorf("%s: slicing is unsupported", e.Path)
		}
		if e.Path == sd.Type {
			continue
		}
		parts := strings.Split(e.Path, ".")
		if parts[0] != sd.Type || strings.Contains(e.Path, "..") || strings.HasSuffix(e.Path, ".") {
			return fmt.Errorf("invalid element path %q", e.Path)
		}
		rule := elementRule{path: parts[1:], min: e.Min, max: -1}
		if e.Max != "" && e.Max != "*" {
			n, err := strconv.Atoi(e.Max)
			if err != nil || n < e.Min {
				return fmt.Errorf("%s: invalid max %q", e.Path, e.Max)
			}
			rule.max = n
		}
		if e.Min < 0 {
			return fmt.Errorf("%s: negative min", e.Path)
		}
		// A constrained 0..1 field can still be an array in the base resource.
		if e.Base.Max != "" || rule.max > 1 || e.Max == "*" {
			repeated := e.Base.Max != "1"
			rule.repeated = &repeated
		}
		for _, t := range e.Type {
			if t.Code == "" {
				return fmt.Errorf("%s: missing type code", e.Path)
			}
			rule.types = append(rule.types, t.Code)
		}
		var fields map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&fields); err != nil {
			return err
		}
		for key, value := range fields {
			if strings.HasPrefix(key, "fixed") {
				if rule.fixed != nil || value == nil {
					return fmt.Errorf("%s: invalid fixed value", e.Path)
				}
				rule.fixed = value
				if len(rule.types) == 0 && len(key) > 5 {
					code := key[5:]
					rule.types = []string{strings.ToLower(code[:1]) + code[1:]}
				}
			}
		}
		if strings.Contains(strings.Join(parts[:len(parts)-1], "."), "[x]") {
			return fmt.Errorf("%s: nested choices are unsupported", e.Path)
		}
		if strings.HasSuffix(e.Path, "[x]") && len(rule.types) == 0 {
			return fmt.Errorf("%s: choice requires type codes", e.Path)
		}
		if rule.min != 0 || rule.max >= 0 || rule.fixed != nil || len(rule.types) > 0 || rule.repeated != nil {
			p.rules = append(p.rules, rule)
		}
	}
	if len(p.rules) == 0 {
		return fmt.Errorf("profile has no supported element rules")
	}
	v[sd.URL] = p
	if sd.Version != "" {
		v[sd.URL+"|"+sd.Version] = p
	}
	return nil
}

func (v localValidator) Validate(ctx context.Context, body Resource, urls []string) ([]Issue, error) {
	typ, _ := body["resourceType"].(string)
	if len(urls) == 0 {
		return []Issue{{Severity: "warning", Code: "incomplete", Diagnostics: "No profile selected. No profile rules checked."}}, nil
	}
	var issues []Issue
	for _, u := range urls {
		p := v[u]
		if p == nil || p.typ != typ {
			issues = append(issues, problem("not-found", typ, fmt.Sprintf("No matching %s profile %q", typ, u)))
			continue
		}
		for _, rule := range p.rules {
			if len(issues) >= maxFindings {
				return issues, nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			rule.check(body, typ, rule.path, &issues)
		}
	}
	return issues, nil
}

// Bound diagnostic allocation for large invalid arrays. Only errors enter this list.
const maxFindings = 100

// Check each repeated parent independently so one sibling cannot satisfy another's minimum.
func (r elementRule) check(parent Resource, path string, parts []string, issues *[]Issue) {
	name := parts[0]
	path += "." + name
	raw, found := parent[name]
	if len(parts) > 1 {
		if !found {
			return
		}
		switch x := raw.(type) {
		case Resource:
			r.check(x, path, parts[1:], issues)
		case []any:
			for i, v := range x {
				if len(*issues) >= maxFindings {
					return
				}
				child, ok := v.(Resource)
				sub := fmt.Sprintf("%s[%d]", path, i)
				if ok {
					r.check(child, sub, parts[1:], issues)
				} else {
					*issues = append(*issues, problem("structure", sub, "Expected object"))
				}
			}
		default:
			*issues = append(*issues, problem("structure", path, "Expected object"))
		}
		return
	}
	report := func(code, message string) { *issues = append(*issues, problem(code, path, message)) }
	if prefix, choice := strings.CutSuffix(name, "[x]"); choice {
		if found {
			report("structure", "Use a typed choice field")
			return
		}
		for key, value := range parent {
			suffix, ok := strings.CutPrefix(key, prefix)
			if !ok || suffix == "" || suffix[0] < 'A' || suffix[0] > 'Z' {
				continue
			}
			if found {
				report("structure", "Expected only one choice value")
				return
			}
			idx := slices.IndexFunc(r.types, func(code string) bool { return strings.ToUpper(code[:1])+code[1:] == suffix })
			if idx < 0 {
				report("structure", "Unsupported choice field "+key)
				return
			}
			raw, found = value, true
			path = strings.TrimSuffix(path, name) + key
			r.types = []string{r.types[idx]}
		}
	}
	values, array := raw.([]any)
	if found && !array {
		values = []any{raw}
	}
	if found && r.repeated != nil && array != *r.repeated {
		report("structure", "Unexpected array or scalar representation")
	}
	if array && len(values) == 0 {
		report("structure", "Empty array")
	}
	if len(values) < r.min {
		report("required", fmt.Sprintf("%s requires at least %d value(s)", path, r.min))
	}
	if r.max >= 0 && len(values) > r.max {
		report("structure", fmt.Sprintf("%s allows at most %d value(s)", path, r.max))
	}
	for i, val := range values {
		if len(*issues) >= maxFindings {
			return
		}
		field := path
		if array {
			field += fmt.Sprintf("[%d]", i)
		}
		if val == nil {
			*issues = append(*issues, problem("structure", field, "Unexpected null value"))
			continue
		}
		if len(r.types) > 0 && !matchesType(val, r.types) {
			*issues = append(*issues, problem("structure", field, "Expected "+strings.Join(r.types, " or ")))
		}
		if r.fixed != nil && !reflect.DeepEqual(val, r.fixed) {
			*issues = append(*issues, problem("value", field, "Value differs from the fixed profile value"))
		}
	}
}

func matchesType(val any, codes []string) bool {
	for _, code := range codes {
		switch strings.TrimPrefix(code, "http://hl7.org/fhirpath/System.") {
		case "boolean", "Boolean":
			if _, ok := val.(bool); ok {
				return true
			}
		case "integer", "Integer", "positiveInt", "unsignedInt":
			if n, ok := val.(json.Number); ok {
				i, err := strconv.ParseInt(n.String(), 10, 32)
				if err == nil && (code != "positiveInt" || i > 0) && (code != "unsignedInt" || i >= 0) {
					return true
				}
			}
		case "decimal", "Decimal":
			if _, ok := val.(json.Number); ok {
				return true
			}
		case "integer64":
			if s, ok := val.(string); ok {
				if _, err := strconv.ParseInt(s, 10, 64); err == nil {
					return true
				}
			}
		case "base64Binary", "canonical", "code", "date", "dateTime", "id", "instant", "markdown", "oid", "string", "time", "uri", "url", "uuid", "xhtml", "String", "Date", "DateTime", "Time":
			if _, ok := val.(string); ok {
				return true
			}
		default:
			if _, ok := val.(Resource); ok {
				return true
			}
		}
	}
	return false
}
