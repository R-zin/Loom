// Command mockupstream runs the fake rate-limited API used by the demo.
package main

import (
	"flag"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/mockupstream"
)

func main() {
	addr := flag.String("addr", ":9000", "listen address")
	keys := flag.String("keys", "demo-key-1,demo-key-2,demo-key-3", "accepted API keys")
	limit := flag.Int("limit", 5, "requests per key and window; 0 means unlimited")
	window := flag.Duration("window", 10*time.Second, "length of the rate limit window")
	latency := flag.Duration("latency", 20*time.Millisecond, "delay before every response")
	flag.Parse()

	s := mockupstream.New(mockupstream.Options{Keys: strings.Split(*keys, ","), Limit: *limit, Window: *window, Latency: *latency})
	srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
