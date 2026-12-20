package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"example.com/devfhir"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	config := flag.String("queries", "", "named query JSON file")
	flag.Parse()
	s := devfhir.New()
	if *config != "" {
		data, err := os.ReadFile(*config)
		if err != nil {
			log.Fatal(err)
		}
		if err = json.Unmarshal(data, &s.ConfiguredQueries); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("devfhir listening on %s", *addr)
	log.Fatal((&http.Server{Addr: *addr, Handler: s, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
