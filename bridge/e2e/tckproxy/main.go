// Command tckproxy forwards to behalfd, adding a client's bearer token: the
// A2A TCK has no way to send credentials. Test harness only (scripts/tck.sh).
//
// usage: TCK_TOKEN=... tckproxy <listen addr> <behalfd URL>
package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
)

func main() {
	if len(os.Args) != 3 || os.Getenv("TCK_TOKEN") == "" {
		log.Fatal("usage: TCK_TOKEN=... tckproxy <listen addr> <behalfd URL>")
	}
	target, err := url.Parse(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	token := os.Getenv("TCK_TOKEN")
	p := httputil.NewSingleHostReverseProxy(target)
	p.FlushInterval = -1 // SSE: flush every write
	director := p.Director
	p.Director = func(r *http.Request) {
		director(r)
		r.Header.Set("Authorization", "Bearer "+token)
	}
	log.Fatal(http.ListenAndServe(os.Args[1], p))
}
