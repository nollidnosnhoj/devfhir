package devfhir

import (
	"github.com/hashicorp/go-memdb"
	"strings"
)

type include struct {
	source  string
	spec    []string
	reverse bool
}

func expand(tx *memdb.Txn, v, root string, entries []Resource, rules []include) []Resource {
	matches := entries
	seen := map[string]bool{}
	primary := map[string]bool{}
	for _, e := range matches {
		path := strings.TrimPrefix(e["fullUrl"].(string), root)
		seen[path] = true
		primary[path] = true
	}
	add := func(doc *record) {
		path := strings.TrimPrefix(doc.Key, v+"/")
		if b := doc.latest().Body; b != nil && !seen[path] {
			seen[path] = true
			entries = append(entries, Resource{"fullUrl": root + path, "resource": b, "search": Resource{"mode": "include"}})
		}
	}
	for _, rule := range rules {
		if rule.reverse {
			for _, doc := range scan(tx, v+"/"+rule.source+"/") {
				for _, ref := range references(doc.latest().Body, rule.spec, root) {
					if primary[ref] {
						add(doc)
						break
					}
				}
			}
		} else {
			for _, e := range matches {
				for _, ref := range references(e["resource"].(Resource), rule.spec, root) {
					if obj, _ := tx.First("docs", "id", v+"/"+ref); obj != nil {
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
