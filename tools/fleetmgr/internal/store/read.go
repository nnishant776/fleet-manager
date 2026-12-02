package store

// The read path: GET and HEAD /v1/bundles/{id}, to anyone. It keeps three
// rules that a separate unit would otherwise enforce (decision D10), and
// read_rules_test.go checks them on this file:
//   - it uses the standard library only;
//   - it shares no mutable state with the write handlers: its only field is
//     the store's directory, and it reads files, nothing else;
//   - it holds no write code: nothing here creates, changes or removes a file.

import (
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	readID      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	readVersion = regexp.MustCompile(`^([0-9]{8})-([0-9a-f]{64})\.age$`)
)

// reader serves the newest version of an id. An unknown id, a retired one and
// one with no version all get the same 404.
type reader struct {
	dir string
}

func (rd reader) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !readID.MatchString(id) {
		readNotFound(w, "-")
		return
	}
	root, err := os.OpenRoot(filepath.Join(rd.dir, id))
	if err != nil {
		readNotFound(w, id)
		return
	}
	defer root.Close()
	if _, err := root.Lstat("retired"); !os.IsNotExist(err) {
		readNotFound(w, id)
		return
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		readNotFound(w, id)
		return
	}
	// Newest first: the names' sequence numbers are zero-padded, so their
	// order is the numbers' order.
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && readVersion.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		f, err := root.Open(name)
		if err != nil {
			// Pruned since the listing: the next one.
			continue
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		m := readVersion.FindStringSubmatch(name)
		seq, _ := strconv.Atoi(m[1])
		etag := `"` + m[2] + `"`
		h := w.Header()
		h.Set("ETag", etag)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		if etagMatches(r.Header.Values("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			slog.Info("read", "id", id, "result", http.StatusNotModified)
			return
		}
		h.Set("X-Fleet-Seq", strconv.Itoa(seq))
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Accept-Ranges", "none")
		h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			io.CopyN(w, f, info.Size())
		}
		slog.Info("read", "id", id, "result", http.StatusOK)
		return
	}
	readNotFound(w, id)
}

// etagMatches reads If-None-Match: a list of entity tags, weak or strong,
// or *.
func etagMatches(values []string, etag string) bool {
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
			if t == "*" || t == etag {
				return true
			}
		}
	}
	return false
}

func readNotFound(w http.ResponseWriter, id string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	io.WriteString(w, `{"error":"not found"}`+"\n")
	slog.Info("read", "id", id, "result", http.StatusNotFound)
}
