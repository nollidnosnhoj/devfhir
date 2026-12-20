package main

import (
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"time"
)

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
