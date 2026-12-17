// Command fakeclaude serves the scripted Messages API for browser tests and
// for trying Foreman without a credential.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/fakeclaude"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8099", "address")
	key := flag.String("key", "", "API key every request must have")
	flag.Parse()
	srv := &http.Server{Addr: *listen, Handler: &fakeclaude.Server{Key: *key}, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("scripted Messages API on http://%s", *listen)
	log.Fatal(srv.ListenAndServe())
}
