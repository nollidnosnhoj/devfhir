package validation

import (
	"fmt"
	"reflect"
	"strings"
)

type sliceRule struct {
	name     string
	item     elementRule
	min, max int
	tests    []discriminator
	rules    []elementRule
}
type discriminator struct {
	path     []string
	expected any
	profile  *profile
	code     string
	binding  binding
}

func patternMatches(val, pattern any) bool {
	switch p := pattern.(type) {
	case Resource:
		obj, ok := val.(Resource)
		if !ok {
			return false
		}
		for k, v := range p {
			if !patternMatches(obj[k], v) {
				return false
			}
		}
	case []any:
		values, ok := val.([]any)
		if !ok {
			return false
		}
		for _, v := range p {
			found := false
			for _, item := range values {
				if patternMatches(item, v) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	default:
		return reflect.DeepEqual(val, pattern)
	}
	return true
}

func (d discriminator) matches(run *validationRun, v any) bool {
	if len(d.path) == 0 {
		if d.binding.set != nil {
			return d.binding.contains(run, v)
		}
		if d.profile != nil {
			obj, ok := v.(Resource)
			if !ok {
				return false
			}
			var findings []Issue
			for _, sub := range d.profile.rules {
				sub.check(run, obj, d.profile.typ, sub.path, &findings)
				for _, issue := range findings {
					if issue.Severity == "error" || issue.Severity == "fatal" {
						return false
					}
				}
				findings = findings[:0]
			}
			return true
		}
		return patternMatches(v, d.expected)
	}
	if list, ok := v.([]any); ok {
		for _, item := range list {
			if d.matches(run, item) {
				return true
			}
		}
		return false
	}
	obj, ok := v.(Resource)
	if !ok {
		return false
	}
	child := obj[d.path[0]]
	d.path = d.path[1:]
	return d.matches(run, child)
}

func (r *registry) datatype(e element) (*profile, error) {
	if len(e.Type) != 1 || e.Type[0].Profile == nil {
		return nil, nil
	}
	t := e.Type[0]
	var url string
	switch v := t.Profile.(type) {
	case string:
		url = v
	case []any:
		if len(v) == 1 {
			url, _ = v[0].(string)
		}
	}
	if url == "" {
		return nil, fmt.Errorf("%s: expected one datatype profile", e.Path)
	}
	p, err := r.compile(url)
	if err != nil {
		return nil, err
	}
	if p.typ != t.Code {
		return nil, fmt.Errorf("%s: expected %s profile, got %s", e.Path, t.Code, p.typ)
	}
	return p, nil
}

func (d *discriminator) constraint(rule elementRule) {
	d.expected = rule.fixed
	if d.expected == nil {
		d.expected = rule.pattern
	}
	if d.expected == nil && rule.binding.Strength == "required" {
		d.binding = rule.binding
	}
}

func (r *registry) slices(rule *elementRule, e element, entries []Resource) error {
	rule.closed = e.Slicing.Rules == "closed"
	rule.ordered = e.Slicing.Ordered
	rule.openAtEnd = e.Slicing.Rules == "openAtEnd"
	for _, entry := range entries {
		id := elementID(entry)
		if stringField(entry, "path") != e.Path || !strings.HasPrefix(id, e.Path+":") {
			continue
		}
		root := strings.Split(e.Path, ".")[0]
		se, sr, err := r.parseRule(root, entry)
		if err != nil {
			return err
		}
		slice := sliceRule{name: strings.TrimPrefix(id, e.Path+":"), min: sr.min, max: sr.max}
		// Slice descendants have the same path as their unsliced counterparts.
		// Rebase their IDs to build rules scoped to one matching item.
		var children []Resource
		for _, child := range entries {
			suffix, ok := strings.CutPrefix(elementID(child), id+".")
			if !ok {
				continue
			}
			copy := Resource{}
			for k, v := range child {
				copy[k] = v
			}
			copy["id"] = "Item." + suffix
			copy["path"] = "Item." + strings.TrimPrefix(stringField(child, "path"), e.Path+".")
			children = append(children, copy)
		}
		slice.rules, err = r.rules("Item", children)
		if err != nil {
			return err
		}
		p, err := r.datatype(se)
		if err != nil {
			return err
		}
		if p != nil {
			slice.rules = append(slice.rules, p.rules...)
		}
		if len(e.Slicing.Discriminator) == 0 {
			return fmt.Errorf("%s: slice requires a discriminator", id)
		}
		for _, disc := range e.Slicing.Discriminator {
			test := discriminator{}
			switch disc.Type {
			case "type":
				if disc.Path != "$this" || len(sr.types) != 1 {
					return fmt.Errorf("%s: expected one type on $this", id)
				}
				test.code = sr.types[0]
			case "profile":
				if disc.Path != "$this" || p == nil {
					return fmt.Errorf("%s: expected one profile on $this", id)
				}
				test.profile = p
			case "value", "pattern":
				if disc.Path == "$this" {
					test.constraint(sr)
				} else {
					test.path = strings.Split(disc.Path, ".")
					for _, sub := range slice.rules {
						if strings.Join(sub.path, ".") == disc.Path {
							test.constraint(sub)
							if test.expected != nil || test.binding.set != nil {
								break
							}
						}
					}
					if disc.Path == "url" && p != nil && p.typ == "Extension" {
						test.expected = p.url
					}
				}
				if test.expected == nil && (test.binding.set == nil || test.binding.set.incomplete && r.terminology == nil) {
					return fmt.Errorf("%s: unresolved discriminator %s", id, disc.Path)
				}
			default:
				return fmt.Errorf("%s: unsupported discriminator %s", id, disc.Type)
			}
			slice.tests = append(slice.tests, test)
		}
		// Apply constraints on the slice itself, independent of its group cardinality.
		sr.min, sr.max, sr.repeated = 0, -1, nil

		slice.item = sr
		rule.slices = append(rule.slices, slice)
	}
	return nil
}

func (r elementRule) checkSlices(run *validationRun, values []any, path string, array bool, issues *[]Issue) {
	counts := make([]int, len(r.slices))
	last := -1
	open := false
	for i, value := range values {
		if len(*issues) >= maxFindings {
			return
		}
		field := path
		if array {
			field = fmt.Sprintf("%s[%d]", path, i)
		}
		matched := false
	next:
		for j, s := range r.slices {
			for _, test := range s.tests {
				if test.code != "" {
					if len(r.types) == 1 && test.code != r.types[0] || !matchesType(value, []string{test.code}) {
						continue next
					}
					continue
				}
				if !test.matches(run, value) {
					continue next
				}
			}
			if matched {
				*issues = append(*issues, Problem("structure", field, "Matches multiple slices"))
				break
			}
			matched = true
			if r.ordered && j < last || r.openAtEnd && open {
				*issues = append(*issues, Problem("structure", field, "Out of slice order"))
			}
			last = j
			counts[j]++
			if obj, ok := value.(Resource); ok {
				for _, rule := range s.rules {
					rule.check(run, obj, field, rule.path, issues)
				}
			}
			s.item.checkValue(run, value, field, issues)
		}
		if !matched {
			open = true
		}
		if !matched && r.closed {
			*issues = append(*issues, Problem("structure", field, "No matching slice in closed group"))
		}
	}
	for j, s := range r.slices {
		if counts[j] < s.min || s.max >= 0 && counts[j] > s.max {
			*issues = append(*issues, Problem("structure", path, fmt.Sprintf("Slice %s has invalid count %d", s.name, counts[j])))
		}
	}
}
