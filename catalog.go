package devfhir

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:generate go run ./internal/gencatalog
//go:embed catalogs/*.json
var definitions embed.FS

var versions = map[string]string{"STU3": "3.0.2", "R4": "4.0.1", "R5": "5.0.0"}

type catalog struct {
	version   string
	resources map[string]map[string][]string
}

func loadCatalog(version string) (*catalog, error) {
	name := strings.ToUpper(strings.TrimSpace(version))
	if versions[name] == "" {
		return nil, fmt.Errorf("unsupported FHIR version %q (expected STU3, R4 or R5)", version)
	}
	data, err := definitions.ReadFile("catalogs/" + strings.ToLower(name) + ".json")
	if err != nil {
		return nil, err
	}
	c := &catalog{version: name}
	if err := json.Unmarshal(data, &c.resources); err != nil {
		return nil, err
	}
	return c, nil
}
