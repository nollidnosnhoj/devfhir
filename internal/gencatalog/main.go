// Command gencatalog extracts simple search paths from HL7 release bundles.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type definition struct {
	ResourceType, Kind, Type, Code, Expression string
	Abstract                                   bool
	Base                                       []string
}

func fetch(version, name string) ([]definition, error) {
	url := "https://hl7.org/fhir/" + version + "/" + name + ".json"
	client := http.Client{Timeout: 90 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	var bundle struct {
		Entry []struct{ Resource json.RawMessage }
	}
	if err := json.NewDecoder(resp.Body).Decode(&bundle); err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	var defs []definition
	for _, e := range bundle.Entry {
		var header struct{ ResourceType string }
		if err := json.Unmarshal(e.Resource, &header); err != nil {
			return nil, err
		}
		if header.ResourceType != "StructureDefinition" && header.ResourceType != "SearchParameter" {
			continue
		}
		var r definition
		if err := json.Unmarshal(e.Resource, &r); err != nil {
			return nil, err
		}
		defs = append(defs, r)
	}
	return defs, nil
}

var (
	where  = regexp.MustCompile(`\.where\((system\s*=\s*'(email|phone)'|resolve\(\) is Patient)\)$`)
	cast   = regexp.MustCompile(`\.(as|ofType)\((\w+)\)| as (\w+)`)
	simple = regexp.MustCompile(`^\w+(\.\w+)+$`)
)

func normalize(expr string) string {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		expr = expr[1 : len(expr)-1]
	}
	expr = where.ReplaceAllString(expr, "")
	return cast.ReplaceAllStringFunc(expr, func(part string) string {
		groups := cast.FindStringSubmatch(part)
		name := groups[2] + groups[3]
		return strings.ToUpper(name[:1]) + name[1:]
	})
}

func generate(v string) error {
	profiles, err := fetch(v, "profiles-resources")
	if err != nil {
		return err
	}
	params, err := fetch(v, "search-parameters")
	if err != nil {
		return err
	}
	types := map[string]map[string][]string{}
	for _, r := range profiles {
		if r.ResourceType == "StructureDefinition" && r.Kind == "resource" && !r.Abstract {
			types[r.Type] = map[string][]string{}
		}
	}
	for _, r := range params {
		if r.Code == "phonetic" || r.Code == "deceased" || r.Type == "composite" || r.Type == "special" {
			continue
		}
		for _, part := range strings.Split(r.Expression, "|") {
			expr := normalize(part)
			if !simple.MatchString(expr) {
				continue
			}
			base, path, _ := strings.Cut(expr, ".")
			fields := types[base]
			if fields == nil || !slices.Contains(r.Base, base) {
				continue
			}
			spec := fields[r.Code]
			if spec == nil {
				spec = []string{r.Type}
			}
			if !slices.Contains(spec, path) {
				spec = append(spec, path)
			}
			fields[r.Code] = spec
		}
	}
	if len(types["Patient"]["name"]) < 2 {
		return fmt.Errorf("missing Patient.name in %s", v)
	}
	data, err := json.MarshalIndent(types, "", "  ")
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d resource types\n", v, len(types))
	return os.WriteFile("catalogs/"+strings.ToLower(v)+".json", append(data, '\n'), 0644)
}

func main() {
	if err := os.MkdirAll("catalogs", 0755); err != nil {
		log.Fatal(err)
	}
	for _, v := range []string{"STU3", "R4", "R5"} {
		if err := generate(v); err != nil {
			log.Fatal(err)
		}
	}
}
