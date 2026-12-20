package validation

import "testing"

func TestSTU3ManifestCompatibility(t *testing.T) {
	p := Package{"example", "1.0.0"}
	idx := packageIndex{Name: p.Name, Version: p.Version, FHIRVersions: []string{"3.0.1"}}
	for _, release := range []Release{{Name: "STU3", Version: "3.0.2"}, {Name: "R4", Version: "4.0.1"}, {Name: "R5", Version: "5.0.0"}} {
		if err := idx.check(p, release); (err == nil) != (release.Name == "STU3") {
			t.Fatal(release.Name, err)
		}
	}
}
