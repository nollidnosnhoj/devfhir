package devfhir

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Package identifies one pinned FHIR implementation guide.
type Package struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

type PackageConfig struct {
	Packages []Package `yaml:"packages"`
	Registry string    `yaml:"registry"`
	CacheDir string    `yaml:"cacheDir"`
	Offline  bool      `yaml:"offline"`
}

type canonical struct{ ResourceType, URL, Version string }
type packageIndex struct {
	Name, Version string
	FHIRVersions  []string
	Legacy        []string `json:"fhir-version-list"`
	Dependencies  map[string]string
	Files         []canonical
}

var packageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,159}$`)
var packageVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+([-+][A-Za-z0-9._-]+)?$`)

func (cfg PackageConfig) install(r *registry) error {
	if len(cfg.Packages) == 0 {
		return nil
	}
	if cfg.Registry == "" {
		cfg.Registry = "https://packages.fhir.org"
	}
	if cfg.CacheDir == "" {
		dir, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		cfg.CacheDir = filepath.Join(dir, "devfhir", "packages")
	}
	// Breadth-first order gives explicit packages precedence over dependencies.
	queue := slices.Clone(cfg.Packages)
	seen := map[Package]bool{}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		if len(seen) >= 128 {
			return fmt.Errorf("too many FHIR packages")
		}
		seen[p] = true
		if !packageName.MatchString(p.Name) || !packageVersion.MatchString(p.Version) || len(p.Version) > 80 {
			return fmt.Errorf("expected pinned package name and version, got %q %q", p.Name, p.Version)
		}
		key := p.Name + "#" + p.Version
		dir := filepath.Join(cfg.CacheDir, key)
		var idx packageIndex
		data, err := os.ReadFile(filepath.Join(dir, "index.json"))
		if os.IsNotExist(err) && !cfg.Offline {
			idx, err = cfg.fetch(p, dir)
		} else if err == nil {
			err = json.Unmarshal(data, &idx)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if err := idx.check(p, r.catalog); err != nil {
			return err
		}
		for i, f := range idx.Files {
			r.register(f, filepath.Join(dir, strconv.Itoa(i)))
		}
		var names []string
		for name := range idx.Dependencies {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			queue = append(queue, Package{name, idx.Dependencies[name]})
		}
	}
	return nil
}

func (idx packageIndex) check(p Package, c *catalog) error {
	if idx.Name != p.Name || idx.Version != p.Version {
		return fmt.Errorf("manifest does not match %s#%s", p.Name, p.Version)
	}
	releases := idx.FHIRVersions
	if len(releases) == 0 {
		releases = idx.Legacy
	}
	// ZIB 2017 declares 3.0.1 in its manifest and uses 3.0.2 snapshots.
	// The registry still checks each StructureDefinition against the server.
	if c.version == "STU3" && slices.Contains(releases, "3.0.1") {
		return nil
	}
	if len(releases) > 0 && !slices.Contains(releases, versions[c.version]) {
		return fmt.Errorf("%s targets %v, expected %s", p.Name, releases, c.version)
	}
	return nil
}

func (cfg PackageConfig) fetch(p Package, dir string) (packageIndex, error) {
	var idx packageIndex
	client := http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(strings.TrimRight(cfg.Registry, "/") + "/" + p.Name + "/" + p.Version)
	if err != nil {
		return idx, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return idx, fmt.Errorf("registry returned %s", resp.Status)
	}
	if err = os.MkdirAll(cfg.CacheDir, 0700); err != nil {
		return idx, err
	}
	tmp, err := os.MkdirTemp(cfg.CacheDir, ".install-")
	if err != nil {
		return idx, err
	}
	defer os.RemoveAll(tmp)
	gz, err := gzip.NewReader(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return idx, err
	}
	defer gz.Close()
	stream := &io.LimitedReader{R: gz, N: 1 << 30}
	tr := tar.NewReader(stream)
	var files []canonical
	manifest := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return idx, err
		}
		// Never use archive paths as filesystem paths or follow links.
		if h.Typeflag != tar.TypeReg || path.Dir(h.Name) != "package" || !strings.HasSuffix(h.Name, ".json") {
			continue
		}
		if h.Size > 64<<20 || len(files) >= 50000 {
			return idx, fmt.Errorf("package resource limit exceeded")
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return idx, err
		}
		if h.Name == "package/package.json" {
			if manifest {
				return idx, fmt.Errorf("duplicate package manifest")
			}
			if err = json.Unmarshal(b, &idx); err != nil {
				return idx, err
			}
			manifest = true
			continue
		}
		var f canonical
		if json.Unmarshal(b, &f) != nil || f.URL == "" {
			continue
		}
		switch f.ResourceType {
		case "StructureDefinition", "ValueSet", "CodeSystem":
			if err = os.WriteFile(filepath.Join(tmp, strconv.Itoa(len(files))), b, 0600); err != nil {
				return idx, err
			}
			files = append(files, f)
		}
	}
	if _, err = io.Copy(io.Discard, stream); err != nil {
		return idx, err
	}
	if stream.N == 0 || !manifest || idx.Name != p.Name || idx.Version != p.Version {
		return idx, fmt.Errorf("invalid package manifest or oversized archive")
	}
	idx.Files = files
	b, err := json.Marshal(idx)
	if err != nil {
		return idx, err
	}
	if err = os.WriteFile(filepath.Join(tmp, "index.json"), b, 0600); err != nil {
		return idx, err
	}
	if err = os.Rename(tmp, dir); err != nil {
		return idx, err
	}
	return idx, nil
}
