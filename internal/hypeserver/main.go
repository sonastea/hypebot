package hypeserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/datastore/user"
)

type HypeServer struct {
	server *http.Server
	admin  *http.Server
}

func NewHypeServer(gs *guild.Store, us *user.Store) (*HypeServer, error) {
	mux := http.NewServeMux()
	mux.Handle("/stats", stats(gs, us))
	private := http.NewServeMux()
	private.HandleFunc("GET /admin/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		a, err := gs.Activity(r.Context())
		if err != nil {
			log.Printf("reading activity: %v", err)
			http.Error(w, "Statistics unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a)
	})

	s := &HypeServer{
		server: &http.Server{
			Addr:              ":3000",
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		},
		admin: &http.Server{
			Addr:              "127.0.0.1:3001",
			Handler:           private,
			ReadHeaderTimeout: 5 * time.Second,
		},
	}

	return s, nil
}

// shutdownTimeout bounds how long Stop waits for in-flight requests.
const shutdownTimeout = 5 * time.Second

func (hs *HypeServer) Run() chan os.Signal {
	log.Println("HypeServer listening on port 3000")
	for _, srv := range []*http.Server{hs.server, hs.admin} {
		go func() {
			if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("HTTP server %s: %s", srv.Addr, err)
			}
		}()
	}

	cleanup := make(chan os.Signal, 1)
	signal.Notify(cleanup, os.Interrupt, syscall.SIGTERM)
	return cleanup
}

func (hs *HypeServer) Stop(sig chan os.Signal) error {
	signal.Stop(sig)

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := errors.Join(hs.server.Shutdown(ctx), hs.admin.Shutdown(ctx)); err != nil {
		return fmt.Errorf("shutdown error: %w", err)
	}

	log.Printf("Shutdown successful\n")

	return nil
}

func stats(gs *guild.Store, us *user.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enableCors(w, r)

		// Request-local: handlers run concurrently.
		servers, serversOK := gs.GetTotalServed()
		users, usersOK := us.GetTotalServed()
		if !serversOK || !usersOK {
			http.Error(w, "Statistics unavailable", http.StatusServiceUnavailable)
			return
		}

		data := map[string]string{
			"servers": strconv.FormatUint(servers, 10),
			"users":   strconv.FormatUint(users, 10),
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(data)
	})
}

func enableCors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
}
