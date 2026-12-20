package devfhir

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (s *Server) history(w http.ResponseWriter, typ, base string, id *string) {
	tx := s.db.Txn(false)
	defer tx.Abort()
	var docs []*record
	if id == nil {
		docs = scan(tx, typ+"/")
	} else {
		docs = []*record{lookupRecord(tx, typ+"/"+*id)}
	}

	entries := []Resource{}
	for _, doc := range docs {
		path := doc.Key
		for i, h := range doc.History {
			target := path
			if h.Method == "POST" {
				target = typ
			}
			e := Resource{
				"fullUrl": strings.TrimSuffix(base, typ) + path,
				"request": Resource{"method": h.Method, "url": target},
				"response": Resource{
					"status":       strconv.Itoa(h.Status),
					"lastModified": h.At,
					"etag":         etag(i + 1),
				},
			}
			if h.Body != nil {
				e["resource"] = h.Body
			}
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i]["response"].(Resource)["lastModified"].(time.Time).After(entries[j]["response"].(Resource)["lastModified"].(time.Time))
	})
	send(w, 200, Resource{"resourceType": "Bundle", "type": "history", "entry": entries, "total": len(entries)})
}
