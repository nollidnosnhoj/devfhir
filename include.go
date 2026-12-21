package devfhir

import (
	"fmt"
	"maps"
	"regexp"
	"strings"

	"github.com/hashicorp/go-memdb"
)

type include struct {
	source  string
	spec    []string
	reverse bool
	iterate bool
}

// ReferenceExtension defines a reference parameter on extensions of a parent element.
type ReferenceExtension struct {
	Path string `yaml:"path"`
	URL  string `yaml:"url"`
}

var elementPath = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(\.[A-Za-z][A-Za-z0-9]*)*$`)
var parameterName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)

// ConfigureIncludes registers reference parameters and per-resource aliases before serving.
func (s *Server) ConfigureIncludes(extensions map[string]ReferenceExtension, aliases map[string]map[string][]string) error {
	c := *s.catalog
	c.resources = maps.Clone(c.resources)
	for key, ext := range extensions {
		typ, name, _ := strings.Cut(key, ":")
		if c.resources[typ] == nil || !parameterName.MatchString(name) || c.parameter(typ, name) != nil || !elementPath.MatchString(ext.Path) || strings.TrimSpace(ext.URL) == "" {
			return fmt.Errorf("invalid or duplicate reference extension %q", key)
		}
		// The separator cannot occur in an element path.
		c.resources[typ] = maps.Clone(c.resources[typ])
		c.resources[typ][name] = []string{"reference", ext.Path + ".extension|" + ext.URL}
	}
	rules := make(map[string]map[string][]include)
	for typ, mapping := range aliases {
		if c.resources[typ] == nil {
			return fmt.Errorf("unknown include alias resource %q", typ)
		}
		rules[typ] = make(map[string][]include)
		for key, values := range mapping {
			if _, ok := c.includeRule(key); !ok || len(values) == 0 {
				return fmt.Errorf("invalid include alias %q", key)
			}
			for _, value := range values {
				rule, ok := c.includeRule(value)
				if !ok {
					return fmt.Errorf("invalid inclusion %q for alias %q", value, key)
				}
				rule.iterate = rule.source != typ
				rules[typ][key] = append(rules[typ][key], rule)
			}
		}
	}
	s.catalog, s.includeAliases = &c, rules
	return nil
}

func (c *catalog) includeRule(value string) (include, bool) {
	src, field, _ := strings.Cut(value, ":")
	spec := c.parameter(src, field)
	return include{source: src, spec: spec}, len(spec) > 0 && spec[0] == "reference"
}

func expand(tx *memdb.Txn, root string, entries []Resource, rules []include) []Resource {
	matches := entries
	seen := map[string]bool{}
	primary := map[string]bool{}
	for _, e := range matches {
		path := strings.TrimPrefix(e["fullUrl"].(string), root)
		seen[path] = true
		primary[path] = true
	}
	add := func(doc *record) {
		path := doc.Key
		if b := doc.latest().Body; b != nil && !seen[path] {
			seen[path] = true
			entries = append(entries, Resource{"fullUrl": root + path, "resource": b, "search": Resource{"mode": "include"}})
		}
	}
	for _, rule := range rules {
		if !rule.reverse {
			continue
		}
		for _, doc := range scan(tx, rule.source+"/") {
			for _, ref := range references(doc.latest().Body, rule.spec, root) {
				if primary[ref] {
					add(doc)
					break
				}
			}
		}
	}
	// Appended entries form a queue. Each local resource is visited at most once.
	for i := 0; i < len(entries); i++ {
		b := entries[i]["resource"].(Resource)
		for _, rule := range rules {
			if rule.reverse || (!rule.iterate && i >= len(matches)) || b["resourceType"] != rule.source {
				continue
			}
			for _, ref := range references(b, rule.spec, root) {
				if !seen[ref] {
					if obj, _ := tx.First("docs", "id", ref); obj != nil {
						add(obj.(*record))
					}
				}
			}
		}
	}
	return entries
}

func references(b Resource, spec []string, root string) []string {
	var out []string
	for _, field := range fields(b, spec) {
		m, _ := field.(Resource)
		ref, _ := m["reference"].(string)
		path := strings.TrimPrefix(ref, root)
		if strings.Count(path, "/") == 1 {
			out = append(out, path)
		}
	}
	return out
}
