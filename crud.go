package devfhir

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/go-memdb"
)

// SetIDFormat selects the format for server-assigned resource IDs before serving.
func (s *Server) SetIDFormat(format string) error {
	switch strings.ToLower(format) {
	case "hex":
		s.uuidIDs = false
	case "uuid":
		s.uuidIDs = true
	default:
		return fmt.Errorf("invalid server.idFormat %q (expected hex or uuid)", format)
	}
	return nil
}

func (s *Server) newID() string {
	if s.uuidIDs {
		return uuid.NewString()
	}
	var b [16]byte
	rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

func lookupRecord(tx *memdb.Txn, key string) *record {
	raw, _ := tx.First("docs", "id", key)
	if raw == nil {
		return &record{Key: key}
	}
	return raw.(*record)
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, tx *memdb.Txn, key, version string) {
	if r.Header.Get("If-None-Exist") != "" {
		fail(w, 400, "Conditional create is unsupported")
		return
	}

	if tx == nil {
		tx = s.db.Txn(false)
		defer tx.Abort()
	}
	doc := lookupRecord(tx, key)
	n := len(doc.History)
	if version != "" {
		n, _ = strconv.Atoi(version)
	}
	if n < 1 || n > len(doc.History) {
		fail(w, 404, "Resource version not found")
		return
	}
	h := doc.History[n-1]
	headers(w, n, h.At)
	if h.Body == nil {
		fail(w, 410, "Resource deleted")
		return
	}
	if r.Header.Get("If-None-Match") == etag(n) {
		w.WriteHeader(304)
		return
	}
	send(w, 200, h.Body)
}

func (s *Server) write(w http.ResponseWriter, r *http.Request, shared *memdb.Txn, typ, id, base string) {
	if r.URL.RawQuery != "" {
		fail(w, 400, "Conditional writes are unsupported")
		return
	}
	if r.Header.Get("If-None-Exist") != "" {
		fail(w, 400, "Conditional create is unsupported")
		return
	}
	var body, findings Resource
	if r.Method == "POST" || r.Method == "PUT" {
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || body["resourceType"] != typ || r.Method == "PUT" && body["id"] != id {
			fail(w, 400, "Expected one matching JSON resource with matching id for PUT")
			return
		}
	}
	key := typ + "/" + id
	tx := shared
	// Only dynamic validation needs to pin a registry to the write transaction.
	if tx == nil && body != nil && s.dynamic {
		tx = s.db.Txn(true)
		defer tx.Abort()
	}
	if body != nil {
		var ok bool
		findings, ok = s.validateWrite(w, r, body, tx)
		if !ok {
			return
		}
	}
	if tx == nil {
		tx = s.db.Txn(true)
		defer tx.Abort()
	}
	doc := lookupRecord(tx, key)
	n := len(doc.History)
	exists := n > 0 && doc.latest().Body != nil
	if match := r.Header.Get("If-Match"); match != "" && (!exists || match != "*" && match != etag(n)) {
		fail(w, 412, "Version conflict")
		return
	}
	now := time.Now().UTC()
	status := 200
	if r.Method == "DELETE" {
		if !exists {
			send(w, 204, nil)
			return
		}
		status = 204
	} else {
		if !exists {
			status = 201
		}
		meta, _ := body["meta"].(Resource)
		if meta == nil {
			meta = Resource{}
		}
		meta["versionId"] = strconv.Itoa(n + 1)
		meta["lastUpdated"] = now.Format(time.RFC3339Nano)
		body["meta"] = meta
		body["id"] = id
	}
	next := &record{key, append(doc.History[:n:n], revision{body, r.Method, now, status})}
	if err := tx.Insert("docs", next); err != nil {
		fail(w, 500, err.Error())
		return
	}
	if s.dynamic && (typ == "StructureDefinition" || typ == "ValueSet" || typ == "CodeSystem") {
		if err := s.refreshRegistry(tx); err != nil {
			send(w, 422, outcome("invalid", err.Error()))
			return
		}
	}
	if shared == nil {
		tx.Commit()
	}
	headers(w, n+1, now)
	w.Header().Set("Location", base+"/"+id+"/_history/"+strconv.Itoa(n+1))
	if status == 204 || r.Header.Get("Prefer") == "return=minimal" {
		send(w, status, nil)
		return
	}
	if body != nil && s.validationEnabled() && s.ValidationMode != ValidationManual && r.Header.Get("Prefer") == "return=OperationOutcome" {
		if findings == nil {
			findings = validationOutcome(nil)
		}
		send(w, status, findings)
		return
	}
	if b, ok := w.(*bundleResponse); ok {
		b.findings = findings
	}
	send(w, status, body)
}

func etag(n int) string { return fmt.Sprintf(`W/"%d"`, n) }
func headers(w http.ResponseWriter, n int, t time.Time) {
	w.Header().Set("ETag", etag(n))
	w.Header().Set("Last-Modified", t.Format(http.TimeFormat))
}
