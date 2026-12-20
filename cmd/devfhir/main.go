package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"example.com/devfhir"
	"gopkg.in/yaml.v3"
)

type settings struct {
	Version string `yaml:"fhirVersion"`
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	Queries string `yaml:"queries"`
}

func configure(args []string) (*devfhir.Server, string, error) {
	flags := flag.NewFlagSet("devfhir", flag.ContinueOnError)
	path := flags.String("config", "", "server YAML configuration file")
	addr := flags.String("addr", "", "listen address (default 127.0.0.1:8080)")
	version := flags.String("fhir-version", "", "FHIR release (STU3, R4 or R5, default R4)")
	queries := flags.String("queries", "", "named query JSON file")
	if err := flags.Parse(args); err != nil {
		return nil, "", err
	}
	if flags.NArg() != 0 {
		return nil, "", fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	cfg := struct {
		Server     settings `yaml:"server"`
		Validation struct {
			devfhir.ValidationOptions `yaml:",inline"`
			devfhir.PackageConfig     `yaml:",inline"`
			Enabled                   *bool                  `yaml:"enabled"`
			Mode                      devfhir.ValidationMode `yaml:"mode"`
			Directories               []string               `yaml:"directories"`
			Profiles                  map[string][]string    `yaml:"profiles"`
		} `yaml:"validation"`
	}{Server: settings{Version: "R4", Host: "127.0.0.1", Port: 8080}}
	if *path != "" {
		f, err := os.Open(*path)
		if err != nil {
			return nil, "", err
		}
		defer f.Close()
		dec := yaml.NewDecoder(f)
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return nil, "", fmt.Errorf("reading %s: %w", *path, err)
		}
	}
	c := cfg.Server
	if v, ok := os.LookupEnv("FHIR_VERSION"); ok {
		c.Version = v
	}
	if host, ok := os.LookupEnv("DEVFHIR_HOST"); ok {
		c.Host = host
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "fhir-version":
			c.Version = *version
		case "queries":
			c.Queries = *queries
		}
	})
	if *addr == "" {
		if c.Port < 1 || c.Port > 65535 {
			return nil, "", fmt.Errorf("invalid server.port %d", c.Port)
		}
		*addr = net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	}
	s, err := devfhir.NewWithVersion(c.Version)
	if err != nil {
		return nil, "", err
	}
	v := cfg.Validation
	if v.Enabled != nil {
		if !*v.Enabled {
			v.Mode = devfhir.ValidationOff
		} else if v.Mode == "" {
			v.Mode = devfhir.ValidationManual
		}
	}
	switch v.Mode {
	case "", devfhir.ValidationOff:
	case devfhir.ValidationManual, devfhir.ValidationWarn, devfhir.ValidationStrict:
		for i, dir := range v.Directories {
			if !filepath.IsAbs(dir) {
				v.Directories[i] = filepath.Join(filepath.Dir(*path), dir)
			}
		}
		if v.CacheDir != "" && !filepath.IsAbs(v.CacheDir) {
			v.CacheDir = filepath.Join(filepath.Dir(*path), v.CacheDir)
		}
		if err := s.ConfigureValidation(v.Directories, v.Profiles, v.PackageConfig, v.ValidationOptions); err != nil {
			return nil, "", fmt.Errorf("validation: %w", err)
		}
		s.ValidationMode = v.Mode
	default:
		return nil, "", fmt.Errorf("invalid validation.mode %q", v.Mode)
	}
	if c.Queries != "" {
		data, err := os.ReadFile(c.Queries)
		if err != nil {
			return nil, "", err
		}
		if err = json.Unmarshal(data, &s.ConfiguredQueries); err != nil {
			return nil, "", err
		}
	}
	return s, *addr, nil
}

func main() {
	s, addr, err := configure(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("devfhir %s listening on %s", s.Version(), addr)
	log.Fatal((&http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
