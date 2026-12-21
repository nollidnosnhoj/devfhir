package validation

import (
	"encoding/json"
	"fmt"
	"strings"
)

type concept struct {
	System, Code      string
	Concept, Contains []concept
}
type selection struct {
	System   string
	Concept  []concept
	ValueSet []string
	Filter   []json.RawMessage
}
type terminology struct {
	Content   string
	Concept   []concept
	Expansion *struct {
		Total, Offset int
		Contains      []concept
	}
	Compose struct{ Include, Exclude []selection }
}
type codeKey struct{ system, code string }
type codeSet struct {
	values     map[codeKey]bool
	codes      map[string]bool
	incomplete bool
}
type binding struct {
	extension                       bool
	Strength, ValueSet, ValueSetURI string
	ValueSetReference               struct{ Reference string }
	set                             *codeSet
}

func (r *registry) bind(b *binding) error {
	if b.Strength != "required" && b.Strength != "extensible" {
		return nil
	}
	if b.ValueSet == "" {
		b.ValueSet = b.ValueSetURI
	}
	if b.ValueSet == "" {
		b.ValueSet = b.ValueSetReference.Reference
	}
	set, err := r.expand("ValueSet " + b.ValueSet)
	b.set = set
	return err
}

func (r *registry) expand(key string) (*codeSet, error) {
	if s := r.sets[key]; s != nil {
		return s, nil
	}
	if r.building[key] || len(r.building) > 64 {
		return nil, fmt.Errorf("circular or excessive terminology dependency at %s", key)
	}
	r.building[key] = true
	defer delete(r.building, key)
	s := &codeSet{values: map[codeKey]bool{}, codes: map[string]bool{}}
	file := r.files[key]
	if file == "" {
		s.incomplete = true
		return s, nil
	}
	data, err := r.read(file)
	if err != nil {
		return nil, err
	}
	var t terminology
	if err = json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	var add func(string, []concept, bool)
	add = func(system string, items []concept, exclude bool) {
		for _, item := range items {
			sys := system
			if item.System != "" {
				sys = item.System
			}
			if item.Code != "" {
				k := codeKey{sys, item.Code}
				if exclude {
					delete(s.values, k)
				} else {
					s.values[k] = true
				}
			}
			add(sys, item.Concept, exclude)
			add(sys, item.Contains, exclude)
		}
	}
	switch {
	case strings.HasPrefix(key, "CodeSystem "):
		add(key[len("CodeSystem "):], t.Concept, false)
		s.incomplete = t.Content != "complete"
	case t.Expansion != nil:
		add("", t.Expansion.Contains, false)
		s.incomplete = t.Expansion.Offset != 0 || t.Expansion.Total > len(s.values)
	default:
		if len(t.Compose.Include) == 0 {
			s.incomplete = true
		}
		for i, groups := range [][]selection{t.Compose.Include, t.Compose.Exclude} {
			for _, g := range groups {
				if len(g.Filter) > 0 || len(g.ValueSet) > 1 || len(g.ValueSet) > 0 && g.System != "" {
					s.incomplete = true
					continue
				}
				if len(g.Concept) > 0 {
					add(g.System, g.Concept, i == 1)
					continue
				}
				next := "CodeSystem " + g.System
				if len(g.ValueSet) > 0 {
					next = "ValueSet " + g.ValueSet[0]
				}
				nested, err := r.expand(next)
				if err != nil {
					return nil, err
				}
				s.incomplete = s.incomplete || nested.incomplete
				for k := range nested.values {
					if i == 1 {
						delete(s.values, k)
					} else {
						s.values[k] = true
					}
				}
			}
		}
	}
	for k := range s.values {
		s.codes[k.code] = true
	}
	r.sets[key] = s
	return s, nil
}

func (b binding) check(run *validationRun, value any, path string, issues *[]Issue) {
	if b.set == nil {
		return
	}
	if b.set.incomplete && run.terminology == nil {
		*issues = append(*issues, Issue{"warning", "incomplete", "Cannot fully expand local ValueSet " + b.ValueSet, []string{path}})
		return
	}
	if b.contains(run, value) || run.err != nil {
		return
	}
	issue := Problem("code-invalid", path, "No code in "+b.ValueSet)
	if b.Strength == "extensible" {
		issue.Severity = "warning"
	}
	*issues = append(*issues, issue)
}

func (s *codeSet) contains(value any) bool {
	if code, ok := value.(string); ok && s.codes[code] {
		return true
	}
	obj, _ := value.(Resource)
	codings, ok := obj["coding"].([]any)
	if !ok {
		codings = []any{obj}
	}
	for _, v := range codings {
		c, _ := v.(Resource)
		if s.values[codeKey{stringField(c, "system"), stringField(c, "code")}] {
			return true
		}
	}
	return false
}

// Reuse the result when both a discriminator and a binding check the same code.
type terminologyKey struct{ url, value string }

func (b binding) contains(run *validationRun, value any) bool {
	// STU3 snapshots can bind an Extension slice directly. Check its coded
	// value, including when a discriminator or remote service uses the binding.
	if b.extension {
		ext, _ := value.(Resource)
		var coded any
		for key, v := range ext {
			if !strings.HasPrefix(key, "value") {
				continue
			}
			if coded != nil {
				return false
			}
			switch key {
			case "valueCode":
				if _, ok := v.(string); !ok {
					return false
				}
			case "valueCoding", "valueCodeableConcept":
				if _, ok := v.(Resource); !ok {
					return false
				}
			default:
				return false
			}
			coded = v
		}
		if coded == nil {
			return false
		}
		value = coded
	}
	if !b.set.incomplete {
		return b.set.contains(value)
	}
	if run.err != nil || run.terminology == nil {
		return false
	}
	data, err := json.Marshal(value)
	if err != nil {
		run.err = err
		return false
	}
	key := terminologyKey{b.ValueSet, string(data)}
	if answer, ok := run.results[key]; ok {
		return answer
	}
	if run.results == nil {
		run.results = map[terminologyKey]bool{}
	}
	answer, err := run.terminology.validateCode(run.ctx, b.ValueSet, value)
	if err != nil {
		run.err = err
		return false
	}
	run.results[key] = answer
	return answer
}
