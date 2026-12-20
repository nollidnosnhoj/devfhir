package validation

import "strings"

// STU3 snapshots sometimes encode a narrowed choice as a named slice even
// when there is no slicing group. Keep real slice IDs and use the concrete
// JSON field for children of a single-type choice.
func normalizeSTU3(entries []Resource) {
	groups := map[string]bool{}
	choices := map[string]string{}
	for _, e := range entries {
		id := elementID(e)
		if e["slicing"] != nil {
			groups[id] = true
		}
		if strings.HasSuffix(id, "[x]") {
			types, _ := e["type"].([]any)
			if len(types) == 1 {
				t, _ := types[0].(Resource)
				if code := stringField(t, "code"); code != "" {
					choices[id] = strings.TrimSuffix(lastSegment(id), "[x]") + strings.ToUpper(code[:1]) + code[1:]
				}
			}
		}
	}
	for _, e := range entries {
		ids := strings.Split(elementID(e), ".")
		paths := strings.Split(stringField(e, "path"), ".")
		if len(ids) != len(paths) {
			continue
		}
		prefix := ""
		for i, part := range ids {
			base, name, sliced := strings.Cut(part, ":")
			if i == 0 && sliced {
				// A datatype profile may qualify the root, e.g. Quantity:simplequantity.
				ids[i] = base
			}
			if sliced && !groups[prefix+base] && (base == name || strings.HasSuffix(base, "[x]") && strings.HasPrefix(name, strings.TrimSuffix(base, "[x]"))) {
				ids[i] = name
				paths[i] = name
				if i == len(ids)-1 {
					delete(e, "sliceName")
					// Preserve the choice on the parent so an alternative JSON key is rejected.
					// Descendants still traverse the concrete JSON name.
					parent, _ := e["base"].(Resource)
					if choice := lastSegment(stringField(parent, "path")); strings.HasSuffix(choice, "[x]") {
						paths[i] = choice
						ids[i] = choice
					}
				}
			}
			if key := choices[prefix+part]; key != "" && i < len(ids)-1 {
				ids[i] = key
				paths[i] = key
			}
			prefix += part + "."
		}
		e["id"] = strings.Join(ids, ".")
		e["path"] = strings.Join(paths, ".")
	}
}
func lastSegment(id string) string { return id[strings.LastIndexByte(id, '.')+1:] }
