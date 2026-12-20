package validation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

type registry struct {
	memory      map[string][]byte
	local       []string
	fhirPath    bool
	terminology *service
	release     Release
	files       map[string]string
	mu          sync.Mutex // protects lazy compilation, compiled profiles are immutable
	compiled    map[string]*profile
	building    map[string]bool
	sets        map[string]*codeSet
}

func (r *registry) register(f canonical, path string) {
	key := f.ResourceType + " " + f.URL
	if r.files[key] == "" {
		r.files[key] = path
	}
	if f.Version != "" && r.files[key+"|"+f.Version] == "" {
		r.files[key+"|"+f.Version] = path
	}
}

func newRegistry(c Release) *registry {
	return &registry{
		release:  c,
		memory:   map[string][]byte{},
		files:    map[string]string{},
		compiled: map[string]*profile{},
		building: map[string]bool{},
		sets:     map[string]*codeSet{},
	}
}
func (r *registry) read(file string) ([]byte, error) {
	if data, ok := r.memory[file]; ok {
		return data, nil
	}
	return os.ReadFile(file)
}

// New prepares a validator without touching the running HTTP server.
func New(release Release, client *http.Client, dirs []string, defaults map[string][]string, cfg PackageConfig, opts ValidationOptions) (Validator, error) {
	if len(opts.SupportedProfiles) > 0 && release.Name != "STU3" {
		return nil, fmt.Errorf("supportedProfiles currently requires STU3")
	}
	if opts.External != "" {
		if opts.Dynamic || opts.FHIRPath || opts.Terminology != "" || len(dirs)+len(cfg.Packages)+len(opts.SupportedProfiles) > 0 {
			return nil, fmt.Errorf("externalValidator requires a separate configuration without native validation options")
		}
		remote, err := newService(opts.External, client)
		if err != nil {
			return nil, err
		}
		return remote, nil
	}
	r := newRegistry(release)
	r.fhirPath = opts.FHIRPath
	var err error
	r.terminology, err = newService(opts.Terminology, client)
	if err != nil {
		return nil, err
	}
	var local []string
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if f.IsDir() || !strings.EqualFold(filepath.Ext(f.Name()), ".json") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var item canonical
			if json.Unmarshal(data, &item) != nil || item.URL == "" {
				return nil, fmt.Errorf("%s: expected a JSON conformance resource with url", path)
			}
			switch item.ResourceType {
			case "StructureDefinition":
				local = append(local, item.URL)
			case "ValueSet", "CodeSystem":
			default:
				return nil, fmt.Errorf("%s: unsupported resource %s", path, item.ResourceType)
			}
			if r.files[item.ResourceType+" "+item.URL] != "" {
				return nil, fmt.Errorf("%s: duplicate canonical %s", path, item.URL)
			}
			r.register(item, path)
		}
	}
	if err := cfg.install(r); err != nil {
		return nil, err
	}
	if !opts.Dynamic && len(local) == 0 && len(cfg.Packages) == 0 {
		return nil, fmt.Errorf("no JSON StructureDefinitions found in validation directories")
	}
	local = append(local, opts.SupportedProfiles...)
	for _, u := range local {
		if _, err := r.compile(u); err != nil {
			return nil, err
		}
	}
	for typ, urls := range defaults {
		for _, u := range urls {
			p, err := r.compile(u)
			if err != nil {
				return nil, err
			}
			if p.typ != typ || !release.HasResource(typ) {
				return nil, fmt.Errorf("no matching %s profile %q", typ, u)
			}
		}
	}
	r.local = local
	return r, nil
}

type definition struct {
	Type, FHIRVersion, BaseDefinition, Kind string
	Snapshot, Differential                  struct{ Element []Resource }
}

func (r *registry) compile(url string) (*profile, error) {
	file := r.files["StructureDefinition "+url]
	if file == "" {
		return nil, fmt.Errorf("missing StructureDefinition %s", url)
	}
	if p := r.compiled[file]; p != nil {
		return p, nil
	}
	if r.building[file] || len(r.building) > 64 {
		return nil, fmt.Errorf("circular or excessive profile dependency at %s", url)
	}
	r.building[file] = true
	defer delete(r.building, file)
	data, err := r.read(file)
	if err != nil {
		return nil, err
	}
	var sd definition
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err = d.Decode(&sd); err != nil {
		return nil, err
	}
	if sd.Kind != "complex-type" && !knownDatatype(sd.Type) && !r.release.HasResource(sd.Type) {
		return nil, fmt.Errorf("%s: unsupported type %s", url, sd.Type)
	}
	if sd.FHIRVersion != "" && sd.FHIRVersion != r.release.Version {
		return nil, fmt.Errorf("%s: FHIR %s does not match %s", url, sd.FHIRVersion, r.release.Name)
	}
	elements := sd.Snapshot.Element
	assignSliceIDs(elements)
	assignSliceIDs(sd.Differential.Element)
	if r.release.Name == "STU3" {
		normalizeSTU3(elements)
		normalizeSTU3(sd.Differential.Element)
	}
	if len(elements) == 0 {
		var inherited []Resource
		base := sd.BaseDefinition
		if base != "" && (base != "http://hl7.org/fhir/StructureDefinition/"+sd.Type || r.files["StructureDefinition "+base] != "") {
			parent, err := r.compile(base)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", url, err)
			}
			if parent.typ != sd.Type {
				return nil, fmt.Errorf("%s: incompatible base type", url)
			}
			inherited = parent.elements
		}
		elements, err = mergeElements(inherited, sd.Differential.Element)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", url, err)
		}
	}
	rules, err := r.rules(sd.Type, elements)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	if len(rules) == 0 {
		return nil, fmt.Errorf("%s: no supported element rules", url)
	}
	canonical, _, _ := strings.Cut(url, "|")
	p := &profile{url: canonical, typ: sd.Type, rules: rules, elements: elements}
	r.compiled[file] = p
	return p, nil
}

func stringField(m Resource, key string) string { s, _ := m[key].(string); return s }
func elementID(e Resource) string {
	if id := stringField(e, "id"); id != "" {
		return id
	}
	id := stringField(e, "path")
	if name := stringField(e, "sliceName"); name != "" {
		id += ":" + name
	}
	return id
}

// A differential may omit element IDs. Infer descendants from the contiguous
// slice block, retaining explicit IDs when the author supplied them.
func assignSliceIDs(elements []Resource) {
	type scope struct{ path, id string }
	var scopes []scope
	for _, e := range elements {
		path := stringField(e, "path")
		for len(scopes) > 0 && !strings.HasPrefix(path, scopes[len(scopes)-1].path+".") {
			scopes = scopes[:len(scopes)-1]
		}
		if len(scopes) > 0 && e["id"] == nil {
			parent := scopes[len(scopes)-1]
			id := parent.id + strings.TrimPrefix(path, parent.path)
			if name := stringField(e, "sliceName"); name != "" {
				id += ":" + name
			}
			e["id"] = id
		}
		if stringField(e, "sliceName") != "" {
			scopes = append(scopes, scope{path, elementID(e)})
		}
	}
}

// Overlay differential fields without mutating a base shared by sibling profiles.
func mergeElements(base, diff []Resource) ([]Resource, error) {
	result := append([]Resource(nil), base...)
	ids := map[string]int{}
	for i, e := range base {
		ids[elementID(e)] = i
	}
	for _, e := range diff {
		i, ok := ids[elementID(e)]
		if !ok {
			result = append(result, e)
			continue
		}
		if err := checkNarrowing(base[i], e); err != nil {
			return nil, err
		}
		merged := Resource{}
		for k, v := range base[i] {
			merged[k] = v
		}
		if merged["base"] == nil && merged["max"] != nil {
			merged["base"] = Resource{"max": merged["max"]}
		}
		for k, v := range e {
			if k == "constraint" {
				// Differential constraints add to inherited invariants on the same path.
				parent, _ := merged[k].([]any)
				child, _ := v.([]any)
				v = append(parent[:len(parent):len(parent)], child...)
			}
			merged[k] = v
		}
		result[i] = merged
	}
	return result, nil
}

func checkNarrowing(base, child Resource) error {
	id := elementID(child)
	min := func(m Resource) int { n, _ := strconv.Atoi(fmt.Sprint(m["min"])); return n }
	if child["min"] != nil && min(child) < min(base) {
		return fmt.Errorf("%s: cannot lower inherited minimum", id)
	}
	oldMax, newMax := stringField(base, "max"), stringField(child, "max")
	if oldMax != "" && oldMax != "*" && newMax != "" {
		old, _ := strconv.Atoi(oldMax)
		n, err := strconv.Atoi(newMax)
		if err != nil || n > old {
			return fmt.Errorf("%s: cannot raise inherited maximum", id)
		}
	}
	for k, v := range child {
		if strings.HasPrefix(k, "fixed") && base[k] != nil && !reflect.DeepEqual(base[k], v) {
			return fmt.Errorf("%s: cannot change inherited fixed value", id)
		}
	}
	return nil
}

func knownDatatype(code string) bool {
	switch code {
	case "Extension", "ContactPoint", "HumanName", "Address", "Identifier", "CodeableConcept", "Coding", "Quantity", "Period", "Reference", "Range", "Ratio", "Annotation", "Timing", "Attachment", "Money", "Signature", "Meta", "Dosage", "Age", "Duration", "Distance", "Count", "SimpleQuantity", "BackboneElement", "Element":
		return true
	}
	return false
}
