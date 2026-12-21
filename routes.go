package devfhir

import (
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
)

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{$}", s.bundle)
	mux.HandleFunc("GET /metadata", func(w http.ResponseWriter, r *http.Request) {
		send(w, 200, s.metadata())
	})

	search := func(w http.ResponseWriter, r *http.Request) {
		s.search(w, r, r.PathValue("type"), s.resourceBase(r))
	}
	mux.HandleFunc("GET /{type}", search)
	mux.HandleFunc("GET /{type}/_search", search)
	mux.HandleFunc("POST /{type}/_search", search)
	mux.HandleFunc("POST /{type}", s.create)
	mux.HandleFunc("POST /{type}/$validate", s.validateRoute)

	mux.HandleFunc("GET /{type}/_history", func(w http.ResponseWriter, r *http.Request) {
		s.history(w, r.PathValue("type"), s.resourceBase(r), nil)
	})
	mux.HandleFunc("GET /{type}/{id}/_history", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		s.history(w, r.PathValue("type"), s.resourceBase(r), &id)
	})
	read := func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("type") + "/" + r.PathValue("id")
		s.read(w, r, bundleState(r).tx, key, r.PathValue("version"))
	}
	write := func(w http.ResponseWriter, r *http.Request) {
		s.write(w, r, bundleState(r).tx, r.PathValue("type"), r.PathValue("id"), s.resourceBase(r))
	}
	mux.HandleFunc("GET /{type}/{id}/_history/{version}", s.instance(read))
	mux.HandleFunc("GET /{type}/{id}", s.instance(read))
	mux.HandleFunc("PUT /{type}/{id}", s.instance(write))
	mux.HandleFunc("DELETE /{type}/{id}", s.instance(write))
	mux.HandleFunc("/{type}/{id}", s.instance(func(w http.ResponseWriter, r *http.Request) {
		fail(w, 405, "Unsupported method")
	}))
	mux.HandleFunc("/", unsupportedInteraction)
	return mux
}

var baseSegment = regexp.MustCompile(`^[a-zA-Z0-9._~-]+$`)

// SetBasePath mounts all interactions under prefix. Call before serving requests.
func (s *Server) SetBasePath(prefix string) error {
	if prefix == "/" || prefix == "" {
		s.basePath = ""
		return nil
	}
	trimmed := strings.TrimSuffix(prefix, "/")
	if !strings.HasPrefix(trimmed, "/") || path.Clean(trimmed) != trimmed {
		return fmt.Errorf("invalid server.basePath %q", prefix)
	}
	for _, part := range strings.Split(trimmed[1:], "/") {
		if !baseSegment.MatchString(part) {
			return fmt.Errorf("invalid server.basePath %q", prefix)
		}
	}
	s.basePath = trimmed
	return nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.basePath != "" {
		suffix, ok := strings.CutPrefix(r.URL.Path, s.basePath)
		if !ok || (suffix != "" && suffix[0] != '/') {
			fail(w, 404, "Outside configured base path")
			return
		}
		r = r.Clone(r.Context())
		if suffix == "" {
			suffix = "/"
		}
		r.URL.Path, r.URL.RawPath = suffix, ""
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if r.URL.Path == "/" && r.Method == "POST" {
		s.mux.ServeHTTP(w, r)
		return
	}
	// Match the decoded FHIR path, including requests with a trailing slash.
	p := "/" + strings.Trim(r.URL.Path, "/")
	typ, _, _ := strings.Cut(p[1:], "/")
	if s.catalog.resources[typ] == nil && !(p == "/metadata" && r.Method == "GET") {
		fail(w, 404, "Unknown resource type for "+s.catalog.version)
		return
	}
	// ServeMux redirects unclean paths and treats HEAD as GET.
	if path.Clean(p) != p {
		fail(w, 400, "Invalid id")
		return
	}
	if r.Method == "HEAD" {
		unsupportedInteraction(w, r)
		return
	}
	if p != r.URL.Path || r.URL.RawPath != "" {
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = p, ""
	}
	s.mux.ServeHTTP(w, r)
}

func unsupportedInteraction(w http.ResponseWriter, r *http.Request) {
	fail(w, 405, "Unsupported interaction")
}

func (s *Server) resourceBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + s.basePath + "/" + r.PathValue("type")
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	state := bundleState(r)
	id := state.assigned
	if id == "" {
		id = s.newID()
	}
	s.write(w, r, state.tx, r.PathValue("type"), id, s.resourceBase(r))
}

func (s *Server) validateRoute(w http.ResponseWriter, r *http.Request) {
	s.validateOperation(w, r, r.PathValue("type"))
}

func (s *Server) instance(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		// Let the operation report disabled validation or a wrong method.
		if id == "$validate" && r.PathValue("version") == "" {
			s.validateRoute(w, r)
			return
		}
		if !validID.MatchString(id) || id == "." || id == ".." {
			fail(w, 400, "Invalid id")
			return
		}
		next(w, r)
	}
}
