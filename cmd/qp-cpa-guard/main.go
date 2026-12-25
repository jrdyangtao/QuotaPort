// Run behind an HTTPS reverse proxy on the same host as a standalone CPA.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/jrdyangtao/QuotaPort/internal/cpaguard"
)

func main() {
	if len(os.Args) != 2 {
		fail()
	}
	f, e := os.Open(os.Args[1])
	if e != nil {
		fail()
	}
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 16384 {
		fail()
	}
	var cfg struct{ Listen, Site, Upstream, Admin, Inference string }
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if d.Decode(&cfg) != nil || d.Decode(&struct{}{}) != io.EOF {
		fail()
	}
	f.Close()
	listen, e := netip.ParseAddrPort(cfg.Listen)
	if e != nil || !listen.Addr().IsLoopback() || listen.Port() == 0 || cfg.Listen == cfg.Upstream {
		fail()
	}
	handler, e := cpaguard.New(cfg.Site, cfg.Upstream, cfg.Admin, cfg.Inference)
	if e != nil {
		fail()
	}
	srv := http.Server{Addr: cfg.Listen, Handler: handler, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 130 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
	if srv.ListenAndServe() != nil {
		fmt.Fprintln(os.Stderr, "guard stopped")
		os.Exit(1)
	}
}
func fail() {
	fmt.Fprintln(os.Stderr, "usage: qp-cpa-guard /path/to/private-config.json (0600, loopback only)")
	os.Exit(2)
}
