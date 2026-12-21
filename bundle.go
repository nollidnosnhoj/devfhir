package devfhir

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/hashicorp/go-memdb"
)

type bundleResponse struct {
	*httptest.ResponseRecorder
	findings Resource
}

type bundleContextKey struct{}

type bundleContext struct {
	tx       *memdb.Txn
	assigned string
}

func bundleState(r *http.Request) bundleContext {
	state, _ := r.Context().Value(bundleContextKey{}).(bundleContext)
	return state
}

type bundleEntry struct {
	FullURL  string
	Resource Resource
	Request  struct{ Method, URL, IfMatch, IfNoneExist string }
	id       string
}

func (s *Server) bundle(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ResourceType, Type string
		Entry              []bundleEntry
	}
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.ResourceType != "Bundle" || (input.Type != "batch" && input.Type != "transaction") || len(input.Entry) == 0 {
		fail(w, 400, "Expected a non-empty transaction or batch Bundle")
		return
	}
	refs := map[string]string{}
	for i := range input.Entry {
		e := &input.Entry[i]
		req := e.Request
		parts := strings.Split(req.URL, "/")
		valid := s.catalog.resources[parts[0]] != nil
		switch req.Method {
		case "POST":
			valid = valid && len(parts) == 1
			e.id = s.newID()
		case "PUT", "GET", "DELETE":
			valid = valid && len(parts) == 2 && validID.MatchString(parts[1])
		default:
			valid = false
		}
		if !valid {
			fail(w, 400, "Bundle entries require POST Type or GET, PUT, DELETE Type/id")
			return
		}
		if input.Type == "transaction" && e.FullURL != "" {
			if _, ok := refs[e.FullURL]; ok {
				fail(w, 400, "Duplicate fullUrl")
				return
			}
			target := req.URL
			if e.id != "" {
				target += "/" + e.id
			}
			refs[e.FullURL] = target
		}
	}
	var tx *memdb.Txn
	if input.Type == "transaction" {
		tx = s.db.Txn(true)
		defer tx.Abort()
	}
	var entries []Resource
	for _, e := range input.Entry {
		rewrite(e.Resource, refs)
		data, _ := json.Marshal(e.Resource)
		state := bundleContext{tx: tx, assigned: e.id}
		child := r.Clone(context.WithValue(r.Context(), bundleContextKey{}, state))
		child.Method = e.Request.Method
		child.URL.Path = s.basePath + "/" + e.Request.URL
		child.URL.RawQuery = ""
		child.Header = make(http.Header)
		child.Header.Set("If-Match", e.Request.IfMatch)
		child.Header.Set("If-None-Exist", e.Request.IfNoneExist)
		child.Body = io.NopCloser(bytes.NewReader(data))
		result := &bundleResponse{ResponseRecorder: httptest.NewRecorder()}
		s.ServeHTTP(result, child)
		if tx != nil && result.Code >= 400 {
			send(w, result.Code, json.RawMessage(result.Body.Bytes()))
			return
		}
		response := Resource{"status": strconv.Itoa(result.Code) + " " + http.StatusText(result.Code)}
		for _, k := range []string{"location", "etag"} {
			if val := result.Header().Get(k); val != "" {
				response[k] = val
			}
		}
		if result.findings != nil {
			response["outcome"] = result.findings
		}
		entry := Resource{"response": response}
		if result.Code >= 400 {
			response["outcome"] = json.RawMessage(result.Body.Bytes())
		} else if result.Body.Len() > 0 {
			entry["resource"] = json.RawMessage(result.Body.Bytes())
		}
		entries = append(entries, entry)
	}
	if tx != nil {
		tx.Commit()
	}
	send(w, 200, Resource{"resourceType": "Bundle", "type": input.Type + "-response", "entry": entries})
}

func rewrite(x any, refs map[string]string) {
	switch y := x.(type) {
	case Resource:
		if ref, ok := y["reference"].(string); ok && refs[ref] != "" {
			y["reference"] = refs[ref]
		}
		for _, child := range y {
			rewrite(child, refs)
		}
	case []any:
		for _, child := range y {
			rewrite(child, refs)
		}
	}
}
