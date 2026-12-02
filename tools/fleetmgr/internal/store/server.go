package store

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Server is the store: the router, the read handler and the write handlers.
type Server struct {
	cfg     *Config
	handler http.Handler
	log     *slog.Logger
}

// New makes the store from its configuration. Its start time is now: a
// signed request made before it is refused, so a replay cannot outlive a
// restart, which forgets the nonces seen.
func New(cfg *Config, log *slog.Logger) (*Server, error) {
	info, err := os.Stat(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", cfg.DataDir)
	}
	now := time.Now
	w := newWriter(cfg, now(), now, sshKeygen{program: cfg.SSHKeygen, signers: cfg.SignersFile}, log)
	if cfg.OIDC != nil {
		keys := newKeySet(cfg.OIDC.Issuer, filepath.Join(cfg.DataDir, ".oidc", "jwks.json"), keysClient(), now)
		w.tokens = newGitHubOIDC(*cfg.OIDC, keys, now)
	}
	return &Server{cfg: cfg, handler: routes(reader{dir: cfg.DataDir}, w, log), log: log}, nil
}

func newWriter(cfg *Config, started time.Time, now func() time.Time, sigs sigVerifier, log *slog.Logger) *writer {
	ci := map[string]bool{}
	for _, p := range cfg.CIPrincipals {
		ci[p] = true
	}
	return &writer{
		cfg:     cfg,
		started: started,
		now:     now,
		sigs:    sigs,
		ci:      ci,
		nonces:  newExpirySet(),
		jtis:    newExpirySet(),
		rate:    newLimiter(),
		failed:  newLimiter(),
		verify:  make(chan struct{}, verifyAtOnce),
		free:    freeBytes,
		log:     log,
	}
}

// Handler is the store's router.
func (s *Server) Handler() http.Handler { return s.handler }

// HTTPServer is net/http's server for the store, with every timeout set.
// It serves plain HTTP: TLS ends at Cloudflare.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:                      s.handler,
		ReadHeaderTimeout:            10 * time.Second,
		ReadTimeout:                  5 * time.Minute,
		WriteTimeout:                 5 * time.Minute,
		IdleTimeout:                  time.Minute,
		MaxHeaderBytes:               64 << 10,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
}

// routes serves exactly the store's API. A known path with another method
// is 405, anything else 404, each with a JSON body. Never http.FileServer.
func routes(read http.Handler, w *writer, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /v1/bundles/{id}", read) // and HEAD
	mux.HandleFunc("PUT /v1/upload/{id}", w.upload)
	mux.HandleFunc("POST /v1/check", w.check)
	mux.HandleFunc("POST /v1/retire/{id}", w.retire)
	mux.HandleFunc("POST /v1/revive/{id}", w.revive)
	for p, allow := range map[string]string{
		"/v1/bundles/{id}": "GET, HEAD",
		"/v1/upload/{id}":  "PUT",
		"/v1/check":        "POST",
		"/v1/retire/{id}":  "POST",
		"/v1/revive/{id}":  "POST",
	} {
		mux.HandleFunc(p, func(rw http.ResponseWriter, r *http.Request) {
			log.Warn("refused", "method", truncate(r.Method, 16), "status", http.StatusMethodNotAllowed)
			rw.Header().Set("Allow", allow)
			writeJSON(rw, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		})
	}
	notFound := func(rw http.ResponseWriter, r *http.Request) {
		log.Warn("refused", "method", truncate(r.Method, 16), "status", http.StatusNotFound)
		writeJSON(rw, http.StatusNotFound, map[string]string{"error": "not found"})
	}
	mux.HandleFunc("/", notFound)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// The request line's target must be exactly a clean path: no
		// query, no escapes (so no encoded slash), no "..", no absolute
		// form, no "*". ServeMux would redirect some of these; here they
		// are 404.
		p := r.URL.Path
		if r.RequestURI != p || p == "" || p[0] != '/' || path.Clean(p) != p {
			notFound(rw, r)
			return
		}
		mux.ServeHTTP(rw, r)
	})
}

// Listener is the socket systemd passes (LISTEN_FDS, socket activation),
// else one on the configured address.
func Listener(cfg *Config) (net.Listener, error) {
	pid, fds := os.Getenv("LISTEN_PID"), os.Getenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_FDNAMES")
	if pid != "" && pid == strconv.Itoa(os.Getpid()) {
		if fds != "1" {
			return nil, fmt.Errorf("systemd passed %q sockets, not one", fds)
		}
		// fd 3, the first passed. net.FileListener takes a copy that is
		// closed on exec; the original is closed here, so ssh-keygen never
		// inherits the socket.
		syscall.CloseOnExec(3)
		f := os.NewFile(3, "systemd socket")
		defer f.Close()
		return net.FileListener(f)
	}
	switch {
	case cfg.Listen == "":
		return nil, errors.New("no socket from systemd, and no listen address in the configuration")
	case strings.HasPrefix(cfg.Listen, "unix:"):
		return net.Listen("unix", strings.TrimPrefix(cfg.Listen, "unix:"))
	default:
		return net.Listen("tcp", cfg.Listen)
	}
}
