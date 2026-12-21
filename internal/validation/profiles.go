package validation

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type profile struct {
	url      string
	typ      string
	elements []Resource
	rules    []elementRule
}
type elementRule struct {
	invariants                 []invariant
	path                       []string
	min, max                   int
	repeated                   *bool
	types                      []string
	fixed                      any
	pattern                    any
	binding                    binding
	slices                     []sliceRule
	closed, ordered, openAtEnd bool
	datatype                   *profile
}

type element struct {
	Constraint           []invariant
	Path, Max, SliceName string
	Min                  int
	Base                 struct{ Max string }
	Type                 []struct {
		Code    string
		Profile any
	}
	Binding binding
	Slicing *struct {
		Rules         string
		Ordered       bool
		Discriminator []struct{ Type, Path string }
	}
}

func (reg *registry) rules(root string, entries []Resource) ([]elementRule, error) {
	var rules []elementRule
	groups := map[string]bool{}
	for _, entry := range entries {
		if entry["slicing"] != nil {
			groups[elementID(entry)] = true
		}
	}
	for _, fields := range entries {
		if group, _, sliced := strings.Cut(elementID(fields), ":"); sliced {
			if !groups[group] {
				return nil, fmt.Errorf("%s: missing slicing definition", group)
			}
			continue
		}
		if reg.release.Name == "STU3" && strings.HasSuffix(stringField(fields, "path"), ".value") {
			if base, _ := fields["base"].(Resource); stringField(base, "path") == "string.value" {
				continue
			}
		}
		e, rule, err := reg.parseRule(root, fields)
		if err != nil {
			return nil, err
		}
		if e.Path == root {
			if len(rule.invariants) > 0 {
				rules = append(rules, rule)
			}
			continue
		}
		rule.datatype, err = reg.datatype(e)
		if err != nil {
			return nil, err
		}
		if e.Slicing != nil {
			if err := reg.slices(&rule, e, entries); err != nil {
				return nil, err
			}
		}
		if len(rule.invariants) > 0 || rule.min != 0 || rule.max >= 0 || rule.fixed != nil || len(rule.types) > 0 || rule.repeated != nil || rule.closed || len(rule.slices) > 0 || rule.binding.set != nil || rule.pattern != nil {
			rules = append(rules, rule)
		}
	}
	// Mark primitive ancestors so traversal reads their underscore properties.
	primitives := map[string]bool{}
	for _, rule := range rules {
		if rule.primitive() {
			primitives[strings.Join(rule.path, ".")] = true
		}
	}
	for _, rule := range rules {
		for i := len(rule.path) - 2; i >= 0; i-- {
			if primitives[strings.Join(rule.path[:i+1], ".")] {
				rule.path[i] = "_" + rule.path[i]
			}
		}
	}
	return rules, nil
}
func (reg *registry) parseRule(root string, fields Resource) (element, elementRule, error) {
	var e element
	var rule elementRule
	raw, err := json.Marshal(fields)
	if err != nil {
		return e, rule, err
	}
	if err = json.Unmarshal(raw, &e); err != nil {
		return e, rule, err
	}
	if reg.fhirPath {
		rule.invariants, err = compileInvariants(e.Constraint)
		if err != nil {
			return e, rule, err
		}
	}
	if e.Path == root {
		return e, rule, nil
	}
	parts := strings.Split(e.Path, ".")
	if parts[0] != root || strings.Contains(e.Path, "..") || strings.HasSuffix(e.Path, ".") {
		return e, rule, fmt.Errorf("invalid element path %q", e.Path)
	}
	rule = elementRule{invariants: rule.invariants, path: parts[1:], min: e.Min, max: -1}
	if e.Max != "" && e.Max != "*" {
		n, err := strconv.Atoi(e.Max)
		if err != nil || n < e.Min {
			return e, rule, fmt.Errorf("%s: invalid max %q", e.Path, e.Max)
		}
		rule.max = n
	}
	if e.Min < 0 {
		return e, rule, fmt.Errorf("%s: negative min", e.Path)
	}
	// A constrained 0..1 field can still be an array in the base resource.
	if e.Base.Max != "" || rule.max > 1 || e.Max == "*" {
		repeated := e.Base.Max != "1"
		rule.repeated = &repeated
	}
	for _, t := range e.Type {
		if t.Code == "" {
			return e, rule, fmt.Errorf("%s: missing type code", e.Path)
		}
		if !slices.Contains(rule.types, t.Code) {
			rule.types = append(rule.types, t.Code)
		}
	}
	for key, value := range fields {
		if strings.HasPrefix(key, "pattern") {
			rule.pattern = value
		}
		if strings.HasPrefix(key, "fixed") {
			if rule.fixed != nil || value == nil {
				return e, rule, fmt.Errorf("%s: invalid fixed value", e.Path)
			}
			rule.fixed = value
			if len(rule.types) == 0 && len(key) > 5 {
				code := key[5:]
				rule.types = []string{strings.ToLower(code[:1]) + code[1:]}
			}
		}
	}
	if strings.Contains(strings.Join(parts[:len(parts)-1], "."), "[x]") {
		return e, rule, fmt.Errorf("%s: nested choices are unsupported", e.Path)
	}
	if strings.HasSuffix(e.Path, "[x]") && len(rule.types) == 0 && rule.max != 0 {
		return e, rule, fmt.Errorf("%s: choice requires type codes", e.Path)
	}

	rule.binding = e.Binding
	rule.binding.extension = len(rule.types) == 1 && rule.types[0] == "Extension"
	if err := reg.bind(&rule.binding); err != nil {
		return e, rule, err
	}
	return e, rule, nil
}

func (v *registry) Validate(ctx context.Context, body Resource, urls []string) ([]Issue, error) {
	typ, _ := body["resourceType"].(string)
	if len(urls) == 0 {
		return []Issue{{Severity: "warning", Code: "incomplete", Diagnostics: "No profile selected. No profile rules checked."}}, nil
	}
	run, cancel, err := v.startRun(ctx, body)
	if err != nil {
		return nil, err
	}
	defer cancel()
	var issues []Issue
	for _, u := range urls {
		if len(issues) >= maxFindings {
			break
		}
		if v.files["StructureDefinition "+u] == "" {
			issues = append(issues, Problem("not-found", typ, fmt.Sprintf("Unknown profile %q", u)))
			continue
		}
		v.mu.Lock()
		p, err := v.compile(u)
		v.mu.Unlock()
		if err != nil {
			issues = append(issues, Problem("not-supported", typ, err.Error()))
			continue
		}
		if p.typ != typ {
			issues = append(issues, Problem("not-found", typ, fmt.Sprintf("No matching %s profile %q", typ, u)))
			continue
		}
		for _, rule := range p.rules {
			if len(issues) >= maxFindings {
				return append(issues, Problem("too-costly", typ, "Validation issue limit reached")), nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			rule.check(run, body, typ, rule.path, &issues)
			if run.err != nil {
				return nil, run.err
			}
		}
	}
	if len(issues) >= maxFindings {
		issues = append(issues, Problem("too-costly", typ, "Validation issue limit reached"))
	}
	// Imported profiles can repeat constraints already present in the snapshot.
	unique := issues[:0]
	for _, issue := range issues {
		if !slices.ContainsFunc(unique, func(prev Issue) bool {
			return prev.Code == issue.Code && prev.Severity == issue.Severity && prev.Diagnostics == issue.Diagnostics && slices.Equal(prev.Expression, issue.Expression)
		}) {
			unique = append(unique, issue)
		}
	}
	return unique, nil
}

// Bound diagnostic allocation for large invalid arrays.
const maxFindings = 100

// Check each repeated parent independently so one sibling cannot satisfy another's minimum.
func (r elementRule) check(run *validationRun, parent Resource, path string, parts []string, issues *[]Issue) {
	if len(parts) == 0 {
		run.evaluate(r.invariants, parent, path, issues)
		return
	}
	if name, ok := strings.CutPrefix(parts[0], "_"); ok && len(parts) > 1 {
		r.checkMetadata(run, parent, name, path+"."+name, parts[1:], issues)
		return
	}
	name := parts[0]
	path += "." + name
	raw, found := parent[name]
	if len(parts) > 1 {
		if !found {
			return
		}
		switch x := raw.(type) {
		case Resource:
			r.check(run, x, path, parts[1:], issues)
		case []any:
			for i, v := range x {
				if len(*issues) >= maxFindings {
					return
				}
				child, ok := v.(Resource)
				sub := fmt.Sprintf("%s[%d]", path, i)
				if ok {
					r.check(run, child, sub, parts[1:], issues)
				} else {
					*issues = append(*issues, Problem("structure", sub, "Expected object"))
				}
			}
		default:
			*issues = append(*issues, Problem("structure", path, "Expected object"))
		}
		return
	}
	report := func(code, message string) { *issues = append(*issues, Problem(code, path, message)) }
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
			name = key
			path = strings.TrimSuffix(path, parts[0]) + key
			r.types = []string{r.types[idx]}
		}
	}
	var metadata []bool
	if meta, ok := parent["_"+name]; ok && r.primitive() {
		metadata = checkPrimitiveMetadata(raw, found, meta, r.repeated, path, issues)
	}
	values, array := raw.([]any)
	if !found && len(metadata) > 0 {
		values = make([]any, len(metadata))
		_, array = parent["_"+name].([]any)
	}
	if found && !array {
		values = []any{raw}
	}
	if len(r.slices) > 0 || r.closed {
		r.checkSlices(run, values, path, array, issues)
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
		if val == nil && i < len(metadata) && metadata[i] && r.fixed == nil && r.pattern == nil && (array || !found) {
			continue
		}
		r.checkValue(run, val, field, issues)
	}
}
func (r elementRule) checkValue(run *validationRun, val any, field string, issues *[]Issue) {
	if obj, ok := val.(Resource); ok && r.datatype != nil {
		for _, sub := range r.datatype.rules {
			sub.check(run, obj, field, sub.path, issues)
		}
	}
	if val == nil {
		*issues = append(*issues, Problem("structure", field, "Unexpected null value"))
		return
	}
	if len(r.types) > 0 && !matchesType(val, r.types) {
		*issues = append(*issues, Problem("structure", field, "Expected "+strings.Join(r.types, " or ")))
	}
	run.evaluate(r.invariants, val, field, issues)
	r.binding.check(run, val, field, issues)
	if r.pattern != nil && !patternMatches(val, r.pattern) {
		*issues = append(*issues, Problem("value", field, "Value does not match profile pattern"))
	}
	if r.fixed != nil && !reflect.DeepEqual(val, r.fixed) {
		*issues = append(*issues, Problem("value", field, "Value differs from the fixed profile value"))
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
