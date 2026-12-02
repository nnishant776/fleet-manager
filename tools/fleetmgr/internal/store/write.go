package store

// The write path: PUT /v1/upload/{id}, POST /v1/check, POST /v1/retire/{id}
// and POST /v1/revive/{id}. Every request goes through the same order, and
// every refusal is logged:
//
//  1. rate: a client address whose identities failed too often this minute
//     is refused before anything is checked;
//  2. method and path: the router's exact patterns (server.go);
//  3. identity: the maintainer's signed request, or CI's token, checked
//     before the body is read; then that identity's own rate;
//  4. room: free space, and for CI the id's versions and bytes;
//  5. body: at most the limit, streamed to a temporary file and hashed; the
//     hash must be the declared one, and the file must be age's;
//  6. dedupe: the newest version's content id is this one: 204;
//  7. order: a manifest older than the newest version's: 409;
//  8. store: the next sequence number, 201.
//
// Logs never hold the Authorization header, a token, X-Fleet-Signature, or
// any byte of a body.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// How far a signed request's time may be from the store's clock.
	signedWindow = 300 * time.Second
	// The largest body of POST /v1/check, and its most items.
	maxCheckBody  = 256 << 10
	maxCheckItems = 1000
	// How many signatures or tokens are checked at once.
	verifyAtOnce = 4
)

type writer struct {
	cfg     *Config
	started time.Time
	now     func() time.Time
	sigs    sigVerifier
	tokens  tokenVerifier // nil when CI has no tokens here
	ci      map[string]bool
	nonces  *expirySet
	jtis    *expirySet
	rate    *limiter // per identity
	failed  *limiter // per client address, of requests with no identity
	verify  chan struct{}
	free    func(string) (int64, error)
	log     *slog.Logger
}

// identity is who a request is from, once checked.
type identity struct {
	ci    bool
	key   string // its rate counter
	label string // for the .meta
	attrs []slog.Attr
}

// record is one request's log line.
type record struct {
	route     string
	method    string
	id        string
	status    int
	reason    string
	who       *identity
	bytes     int64
	contentID string
	seq       int
}

func (w *writer) logRecord(rec *record) {
	attrs := []slog.Attr{
		slog.String("route", rec.route),
		slog.String("method", rec.method),
		slog.String("id", rec.id),
		slog.Int("status", rec.status),
		slog.String("result", truncate(rec.reason, 200)),
	}
	if rec.who != nil {
		attrs = append(attrs, rec.who.attrs...)
	}
	if rec.bytes > 0 {
		attrs = append(attrs, slog.Int64("bytes", rec.bytes))
	}
	if rec.contentID != "" {
		attrs = append(attrs, slog.String("content_id", rec.contentID))
	}
	if rec.seq > 0 {
		attrs = append(attrs, slog.Int("seq", rec.seq))
	}
	level := slog.LevelInfo
	if rec.status >= 400 {
		level = slog.LevelWarn
	}
	w.log.LogAttrs(context.Background(), level, "write", attrs...)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// refuse answers {"error": reason} and records it.
func (w *writer) refuse(rw http.ResponseWriter, rec *record, code int, reason string) {
	rec.status, rec.reason = code, reason
	writeJSON(rw, code, map[string]string{"error": publicReason(code)})
}

// publicReason is the short reason a client is told; the log has the
// detail.
func publicReason(code int) string {
	switch code {
	case http.StatusBadRequest:
		return "malformed request"
	case http.StatusUnauthorized:
		return "no valid identity"
	case http.StatusForbidden:
		return "not allowed"
	case http.StatusNotFound:
		return "not found"
	case http.StatusConflict:
		return "a newer manifest is stored"
	case http.StatusRequestEntityTooLarge:
		return "body too large"
	case http.StatusUnprocessableEntity:
		return "body is not age, or not the declared hash"
	case http.StatusTooManyRequests:
		return "too many requests"
	case http.StatusInsufficientStorage:
		return "no room"
	default:
		return "internal error"
	}
}

func writeJSON(rw http.ResponseWriter, code int, v any) {
	data, _ := json.Marshal(v)
	h := rw.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	rw.WriteHeader(code)
	rw.Write(append(data, '\n'))
}

// clientAddr is the address the rate limit of unchecked requests counts by:
// Cloudflare's CF-Connecting-IP, else the connection's.
func clientAddr(r *http.Request) string {
	if ip := net.ParseIP(r.Header.Get("CF-Connecting-IP")); ip != nil {
		return ip.String()
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// single is a header that is sent at most once.
func single(r *http.Request, name string) (string, bool) {
	v := r.Header.Values(name)
	switch len(v) {
	case 0:
		return "", true
	case 1:
		return v[0], true
	default:
		return "", false
	}
}

// notApplicable: a header for a field the request has not is absent or "-".
func notApplicable(r *http.Request, names ...string) bool {
	for _, n := range names {
		v, ok := single(r, n)
		if !ok || (v != "" && v != "-") {
			return false
		}
	}
	return true
}

// begin is the first step of every write request: the rate of the client's
// failed identities. It is false when the request has been refused.
func (w *writer) begin(rw http.ResponseWriter, r *http.Request, rec *record) bool {
	if w.failed.over(clientAddr(r), w.cfg.Limits.UnverifiedPerMinute, w.now()) {
		w.refuse(rw, rec, http.StatusTooManyRequests, "too many requests without a valid identity from this address")
		return false
	}
	return true
}

// identify checks the request's identity: a signed request over s, whose
// Method, Host, Path and content fields the caller has set, or a token.
// Then that identity's rate. On a refusal it has answered, and is nil.
func (w *writer) identify(rw http.ResponseWriter, r *http.Request, rec *record, s Signed) *identity {
	auth, okA := single(r, "Authorization")
	sig, okS := single(r, "X-Fleet-Signature")
	if !okA || !okS {
		w.refuse(rw, rec, http.StatusBadRequest, "an identity header is repeated")
		return nil
	}
	var who *identity
	switch {
	case auth != "" && sig != "":
		w.noIdentity(rw, r, rec, "both a token and a signature")
		return nil
	case auth != "":
		who = w.identifyToken(rw, r, rec, auth)
	case sig != "":
		who = w.identifySigned(rw, r, rec, s, sig)
	default:
		w.noIdentity(rw, r, rec, "no identity")
		return nil
	}
	if who == nil {
		return nil
	}
	rec.who = who
	if !w.rate.take(who.key, w.cfg.Limits.PerMinute, w.now()) {
		w.refuse(rw, rec, http.StatusTooManyRequests, "this identity's rate")
		return nil
	}
	return who
}

// noIdentity refuses with 401 and counts it against the client's address.
func (w *writer) noIdentity(rw http.ResponseWriter, r *http.Request, rec *record, reason string) {
	w.failed.hit(clientAddr(r), w.now())
	w.refuse(rw, rec, http.StatusUnauthorized, reason)
}

func (w *writer) acquire(ctx context.Context) bool {
	select {
	case w.verify <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (w *writer) release() { <-w.verify }

func (w *writer) identifySigned(rw http.ResponseWriter, r *http.Request, rec *record, s Signed, sig string) *identity {
	principal, ok1 := single(r, "X-Fleet-Principal")
	t, ok2 := single(r, "X-Fleet-Time")
	nonce, ok3 := single(r, "X-Fleet-Nonce")
	if !ok1 || !ok2 || !ok3 || !principalPattern.MatchString(principal) {
		w.refuse(rw, rec, http.StatusBadRequest, "signed request headers")
		return nil
	}
	s.Time, s.Nonce = t, nonce
	message, err := s.String()
	if err != nil {
		w.refuse(rw, rec, http.StatusBadRequest, "signed request field: "+err.Error())
		return nil
	}
	when, _ := parseTime(s.Time)
	now := w.now()
	if when.Before(w.started) {
		w.noIdentity(rw, r, rec, "signed before the service started")
		return nil
	}
	if d := now.Sub(when); d > signedWindow || d < -signedWindow {
		w.noIdentity(rw, r, rec, "signed time too far from now")
		return nil
	}
	raw, err := decodeSignature(sig)
	if err != nil {
		w.noIdentity(rw, r, rec, err.Error())
		return nil
	}
	if !w.acquire(r.Context()) {
		w.refuse(rw, rec, http.StatusServiceUnavailable, "gone while waiting")
		return nil
	}
	fingerprint, err := w.sigs.Verify(r.Context(), principal, raw, []byte(message))
	w.release()
	if err != nil {
		w.noIdentity(rw, r, rec, "signature: "+err.Error())
		return nil
	}
	who := &identity{
		ci:    w.ci[principal],
		key:   "key " + fingerprint,
		label: fmt.Sprintf("%s %s", principal, fingerprint),
		attrs: []slog.Attr{slog.String("principal", principal), slog.String("key", fingerprint)},
	}
	if !w.nonces.add(fingerprint+" "+nonce, when.Add(signedWindow), now) {
		rec.who = who
		w.noIdentity(rw, r, rec, "nonce used before")
		return nil
	}
	return who
}

func (w *writer) identifyToken(rw http.ResponseWriter, r *http.Request, rec *record, auth string) *identity {
	scheme, token, _ := strings.Cut(auth, " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		w.noIdentity(rw, r, rec, "authorization is not a bearer token")
		return nil
	}
	if w.tokens == nil {
		w.noIdentity(rw, r, rec, "tokens are not taken by this store")
		return nil
	}
	if !w.acquire(r.Context()) {
		w.refuse(rw, rec, http.StatusServiceUnavailable, "gone while waiting")
		return nil
	}
	c, err := w.tokens.Verify(r.Context(), token)
	w.release()
	if err != nil {
		w.noIdentity(rw, r, rec, err.Error())
		return nil
	}
	who := &identity{
		ci:    true,
		key:   "github " + c.RepositoryID,
		label: fmt.Sprintf("github-actions repository_id=%s run_id=%s run_attempt=%s", c.RepositoryID, c.RunID, c.RunAttempt),
		attrs: []slog.Attr{
			slog.String("repository_id", c.RepositoryID),
			slog.String("ref", c.Ref),
			slog.String("job_workflow_ref", c.JobWorkflowRef),
			slog.String("run_id", c.RunID),
			slog.String("run_attempt", c.RunAttempt),
			slog.String("jti", c.JTI),
		},
	}
	if !w.jtis.add(c.JTI, c.Expiry, w.now()) {
		rec.who = who
		w.noIdentity(rw, r, rec, "token used before")
		return nil
	}
	return who
}

func (w *writer) upload(rw http.ResponseWriter, r *http.Request) {
	rec := &record{route: "upload", method: r.Method, id: "-"}
	defer w.logRecord(rec)
	id := r.PathValue("id")
	if !idPattern.MatchString(id) {
		w.refuse(rw, rec, http.StatusNotFound, "id")
		return
	}
	rec.id = id
	if !w.begin(rw, r, rec) {
		return
	}
	sum, ok1 := single(r, "X-Fleet-Content-SHA256")
	cid, ok2 := single(r, "X-Fleet-Content-ID")
	mt, ok3 := single(r, "X-Fleet-Manifest-Time")
	if !ok1 || !ok2 || !ok3 || !hex64Pattern.MatchString(sum) || !hex64Pattern.MatchString(cid) || !validTime(mt) {
		w.refuse(rw, rec, http.StatusBadRequest, "upload headers")
		return
	}
	rec.contentID = cid
	who := w.identify(rw, r, rec, Signed{
		Method: http.MethodPut, Host: w.cfg.Hostname, Path: r.URL.Path,
		BodySHA256: sum, ContentID: cid, ManifestTime: mt,
	})
	if who == nil {
		return
	}

	dir := filepath.Join(w.cfg.DataDir, id)
	st, err := scanID(dir)
	if err != nil {
		w.refuse(rw, rec, http.StatusInternalServerError, err.Error())
		return
	}
	if st.retired {
		w.refuse(rw, rec, http.StatusForbidden, "the id is retired")
		return
	}
	if who.ci && len(st.versions) == 0 {
		w.refuse(rw, rec, http.StatusForbidden, "no such id: only the maintainer makes one")
		return
	}

	lim := w.cfg.Limits
	free, err := w.free(w.cfg.DataDir)
	if err != nil {
		w.refuse(rw, rec, http.StatusInternalServerError, err.Error())
		return
	}
	if free-max(r.ContentLength, 0) < lim.MinFreeBytes {
		w.refuse(rw, rec, http.StatusInsufficientStorage, "the store's filesystem is short of room")
		return
	}
	if who.ci && (len(st.versions) >= lim.CIMaxVersions || st.bytes+max(r.ContentLength, 0) > lim.CIMaxBytes) {
		w.refuse(rw, rec, http.StatusInsufficientStorage, "the id holds as much as CI may add, until it is pruned")
		return
	}

	if r.ContentLength > lim.MaxBodyBytes {
		w.refuse(rw, rec, http.StatusRequestEntityTooLarge, "body over the limit")
		return
	}
	if !who.ci {
		if err := os.Mkdir(dir, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
			w.refuse(rw, rec, http.StatusInternalServerError, err.Error())
			return
		}
	}
	body, err := receive(dir, http.MaxBytesReader(rw, r.Body, lim.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			w.refuse(rw, rec, http.StatusRequestEntityTooLarge, "body over the limit")
		} else {
			w.refuse(rw, rec, http.StatusBadRequest, "body: "+err.Error())
		}
		return
	}
	rec.bytes = body.size
	if body.sha256 != sum {
		os.Remove(body.path)
		w.refuse(rw, rec, http.StatusUnprocessableEntity, "body does not match its declared hash")
		return
	}
	if !body.isAge {
		os.Remove(body.path)
		w.refuse(rw, rec, http.StatusUnprocessableEntity, "body is not an age file")
		return
	}

	seq, err := commit(dir, body, meta{
		ContentID:    cid,
		ManifestTime: mt,
		Identity:     who.label,
		Uploaded:     w.now().UTC().Format(time.RFC3339),
	})
	switch {
	case errors.Is(err, errDuplicate):
		rec.status, rec.reason = http.StatusNoContent, "unchanged"
		rw.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errOlder):
		w.refuse(rw, rec, http.StatusConflict, "a newer manifest is stored")
	case errors.Is(err, errRetired):
		w.refuse(rw, rec, http.StatusForbidden, "the id is retired")
	case err != nil:
		w.refuse(rw, rec, http.StatusInternalServerError, err.Error())
	default:
		rec.status, rec.reason, rec.seq = http.StatusCreated, "stored", seq
		writeJSON(rw, http.StatusCreated, map[string]int{"seq": seq})
	}
}

type checkRequest struct {
	Items []struct {
		ID        string `json:"id"`
		ContentID string `json:"content_id"`
	} `json:"items"`
}

// check answers which ids' newest version has another content id, and
// which ids have no version to compare (unknown, empty or retired), so CI
// builds and uploads only those that changed.
func (w *writer) check(rw http.ResponseWriter, r *http.Request) {
	rec := &record{route: "check", method: r.Method, id: "-"}
	defer w.logRecord(rec)
	if !w.begin(rw, r, rec) {
		return
	}
	sum, ok := single(r, "X-Fleet-Content-SHA256")
	if !ok || (sum != "" && !hex64Pattern.MatchString(sum)) || !notApplicable(r, "X-Fleet-Content-ID", "X-Fleet-Manifest-Time") {
		w.refuse(rw, rec, http.StatusBadRequest, "check headers")
		return
	}
	who := w.identify(rw, r, rec, Signed{
		Method: http.MethodPost, Host: w.cfg.Hostname, Path: r.URL.Path,
		BodySHA256: sum, ContentID: "-", ManifestTime: "-",
	})
	if who == nil {
		return
	}
	if r.ContentLength > maxCheckBody {
		w.refuse(rw, rec, http.StatusRequestEntityTooLarge, "body over the limit")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxCheckBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			w.refuse(rw, rec, http.StatusRequestEntityTooLarge, "body over the limit")
		} else {
			w.refuse(rw, rec, http.StatusBadRequest, "body: "+err.Error())
		}
		return
	}
	rec.bytes = int64(len(data))
	if h := sha256.Sum256(data); sum != "" && hex.EncodeToString(h[:]) != sum {
		w.refuse(rw, rec, http.StatusUnprocessableEntity, "body does not match its declared hash")
		return
	}
	var req checkRequest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		w.refuse(rw, rec, http.StatusBadRequest, "check body is not the expected JSON")
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		w.refuse(rw, rec, http.StatusBadRequest, "check body is not the expected JSON")
		return
	}
	if len(req.Items) > maxCheckItems {
		w.refuse(rw, rec, http.StatusBadRequest, "too many items")
		return
	}
	for _, it := range req.Items {
		if !idPattern.MatchString(it.ID) || !hex64Pattern.MatchString(it.ContentID) {
			w.refuse(rw, rec, http.StatusBadRequest, "check item")
			return
		}
	}
	answer := struct {
		Changed []string `json:"changed"`
		Unknown []string `json:"unknown"`
	}{Changed: []string{}, Unknown: []string{}}
	seen := map[string]bool{}
	for _, it := range req.Items {
		if seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		dir := filepath.Join(w.cfg.DataDir, it.ID)
		st, err := scanID(dir)
		newest, ok := st.newest()
		if err != nil || st.retired || !ok {
			answer.Unknown = append(answer.Unknown, it.ID)
			continue
		}
		if m, err := readMeta(dir, newest.seq); err != nil || m.ContentID != it.ContentID {
			answer.Changed = append(answer.Changed, it.ID)
		}
	}
	rec.status, rec.reason = http.StatusOK, fmt.Sprintf("%d items, %d changed, %d unknown", len(seen), len(answer.Changed), len(answer.Unknown))
	writeJSON(rw, http.StatusOK, answer)
}

func (w *writer) retire(rw http.ResponseWriter, r *http.Request) { w.mark(rw, r, "retire", true) }
func (w *writer) revive(rw http.ResponseWriter, r *http.Request) { w.mark(rw, r, "revive", false) }

// mark retires or revives an id: the maintainer only, idempotent.
func (w *writer) mark(rw http.ResponseWriter, r *http.Request, route string, retired bool) {
	rec := &record{route: route, method: r.Method, id: "-"}
	defer w.logRecord(rec)
	id := r.PathValue("id")
	if !idPattern.MatchString(id) {
		w.refuse(rw, rec, http.StatusNotFound, "id")
		return
	}
	rec.id = id
	if !w.begin(rw, r, rec) {
		return
	}
	if !notApplicable(r, "X-Fleet-Content-SHA256", "X-Fleet-Content-ID", "X-Fleet-Manifest-Time") || r.ContentLength != 0 {
		w.refuse(rw, rec, http.StatusBadRequest, route+" takes no body")
		return
	}
	who := w.identify(rw, r, rec, Signed{
		Method: http.MethodPost, Host: w.cfg.Hostname, Path: r.URL.Path,
		BodySHA256: "-", ContentID: "-", ManifestTime: "-",
	})
	if who == nil {
		return
	}
	if who.ci {
		w.refuse(rw, rec, http.StatusForbidden, "only the maintainer may "+route)
		return
	}
	if err := setRetired(filepath.Join(w.cfg.DataDir, id), retired); err != nil {
		w.refuse(rw, rec, http.StatusInternalServerError, err.Error())
		return
	}
	rec.status, rec.reason = http.StatusNoContent, route+"d"
	rw.WriteHeader(http.StatusNoContent)
}
