package validation

import (
	"fmt"
	"strings"
)

func (r elementRule) primitive() bool {
	if len(r.types) != 1 {
		return false
	}
	t := r.types[0]
	return strings.HasPrefix(t, "http://hl7.org/fhirpath/System.") || len(t) > 0 && t[0] >= 'a' && t[0] <= 'z' && !strings.Contains(t, ":")
}

// Primitive values and their metadata occupy parallel JSON properties. A
// missing metadata entry must still be checked for required child extensions.
func (r elementRule) checkMetadata(run *validationRun, parent Resource, name, path string, parts []string, issues *[]Issue) {
	raw, hasValue := parent[name]
	meta, hasMeta := parent["_"+name]
	if !hasValue && !hasMeta {
		return
	}
	values, va := raw.([]any)
	items, ma := meta.([]any)
	if !va && !ma {
		obj, _ := meta.(Resource)
		r.check(run, obj, path, parts, issues)
		return
	}
	for i := 0; i < max(len(values), len(items)) && len(*issues) < maxFindings; i++ {
		var obj Resource
		if i < len(items) {
			obj, _ = items[i].(Resource)
		}
		r.check(run, obj, fmt.Sprintf("%s[%d]", path, i), parts, issues)
	}
}

func checkPrimitiveMetadata(raw any, found bool, meta any, repeated *bool, path string, issues *[]Issue) []bool {
	values, va := raw.([]any)
	items, ma := meta.([]any)
	if found && va != ma || repeated != nil && *repeated != ma {
		*issues = append(*issues, Problem("structure", path, "Primitive metadata must match the element's array representation"))
		return nil
	}
	if !ma {
		items = []any{meta}
	}
	if ma && (len(items) == 0 || found && len(values) != len(items)) {
		*issues = append(*issues, Problem("structure", path, "Primitive values and metadata must have matching lengths"))
		return nil
	}
	valid := make([]bool, len(items))
	for i, v := range items {
		if len(*issues) >= maxFindings {
			break
		}
		if v == nil && ma && found && values[i] != nil {
			continue
		}
		obj, ok := v.(Resource)
		ext, _ := obj["extension"].([]any)
		if _, present := obj["extension"]; present && len(ext) == 0 {
			*issues = append(*issues, Problem("structure", path, "Expected a non-empty extension array"))
			continue
		}
		for j, item := range ext {
			if len(*issues) >= maxFindings {
				break
			}
			extension, _ := item.(Resource)
			if stringField(extension, "url") == "" {
				*issues = append(*issues, Problem("required", fmt.Sprintf("%s.extension[%d].url", path, j), "Extension requires a URL"))
			}
		}
		if !ok || len(ext) == 0 && stringField(obj, "id") == "" {
			*issues = append(*issues, Problem("structure", path, "Expected primitive metadata with id or extensions"))
			continue
		}
		valid[i] = len(ext) > 0
	}
	return valid
}
