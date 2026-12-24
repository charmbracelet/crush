//go:build profile

package main

import (
	"log/slog"
	"net/http"
	"net/http/pprof"
)

func startProfiling() {
	go func() {
		slog.Info("Serving pprof at localhost:6060")
		if err := http.ListenAndServe("localhost:6060", profilingMux()); err != nil {
			slog.Error("Failed to pprof listen", "error", err)
		}
	}()
}

// profilingMux serves only pprof. Importing net/http/pprof still registers
// its handlers on http.DefaultServeMux, but a private mux keeps this server
// from also exposing whatever else dependencies registered there.
func profilingMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}
