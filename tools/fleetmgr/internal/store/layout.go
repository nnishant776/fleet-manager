package store

// The store on disk, as the write handlers and the prune see it:
//
//	<data_dir>/<id>/<seq>-<sha256>.age  a version: seq is %08d, sha256 the file's
//	<data_dir>/<id>/<seq>.meta          beside it: content id, manifest time, size, who, when
//	<data_dir>/<id>/retired             the id is retired
//	<data_dir>/<id>/.lock               taken with flock for every change
//	<data_dir>/<id>/.tmp-*              a write in progress, or left by a crash
//
// A version is written to a temporary file, synced, and linked to its name,
// which fails if the name exists, so nothing is ever overwritten. Its .meta
// is linked first, so a version never lacks one.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const ageHeader = "age-encryption.org/v1\n"

var (
	versionName = regexp.MustCompile(`^([0-9]{8})-([0-9a-f]{64})\.age$`)
	metaName    = regexp.MustCompile(`^([0-9]{8})\.meta$`)
)

const maxSeq = 99_999_999

type version struct {
	seq  int
	sha  string
	name string
	size int64
}

// meta is <seq>.meta.
type meta struct {
	Seq          int    `json:"seq"`
	SHA256       string `json:"sha256"`
	ContentID    string `json:"content_id"`
	ManifestTime string `json:"manifest_time"`
	Size         int64  `json:"size"`
	Identity     string `json:"identity"`
	Uploaded     string `json:"uploaded"`
}

type idState struct {
	versions []version // oldest first
	metas    []int     // the sequence numbers that have a .meta
	retired  bool
	maxSeq   int // the highest sequence number of a version or a .meta
	bytes    int64
}

func (s idState) newest() (version, bool) {
	if len(s.versions) == 0 {
		return version{}, false
	}
	return s.versions[len(s.versions)-1], true
}

// scanID reads an id's directory; one that does not exist is empty.
func scanID(dir string) (idState, error) {
	var st idState
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	for _, e := range entries {
		name := e.Name()
		if name == "retired" {
			st.retired = true
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		if m := versionName.FindStringSubmatch(name); m != nil {
			info, err := e.Info()
			if err != nil {
				continue
			}
			seq, _ := strconv.Atoi(m[1])
			st.versions = append(st.versions, version{seq: seq, sha: m[2], name: name, size: info.Size()})
			st.bytes += info.Size()
			st.maxSeq = max(st.maxSeq, seq)
		} else if m := metaName.FindStringSubmatch(name); m != nil {
			seq, _ := strconv.Atoi(m[1])
			st.metas = append(st.metas, seq)
			st.maxSeq = max(st.maxSeq, seq)
		}
	}
	sort.Slice(st.versions, func(i, j int) bool { return st.versions[i].seq < st.versions[j].seq })
	return st, nil
}

func metaPath(dir string, seq int) string {
	return filepath.Join(dir, fmt.Sprintf("%08d.meta", seq))
}

func readMeta(dir string, seq int) (meta, error) {
	var m meta
	data, err := os.ReadFile(metaPath(dir, seq))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Seq != seq || !hex64Pattern.MatchString(m.ContentID) || !validTime(m.ManifestTime) {
		return m, fmt.Errorf("%s is damaged", metaPath(dir, seq))
	}
	return m, nil
}

// lockID takes the id's flock, which every change to the id holds: the
// write handlers, retire and revive, and the prune.
func lockID(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDONLY|os.O_CREATE|syscall.O_NOFOLLOW, 0o640)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// received is a body streamed to a temporary file in the id's directory.
type received struct {
	path   string
	size   int64
	sha256 string
	isAge  bool
}

// prefix keeps the first n bytes written through it.
type prefix struct {
	buf []byte
	n   int
}

func (p *prefix) Write(b []byte) (int, error) {
	if room := p.n - len(p.buf); room > 0 {
		p.buf = append(p.buf, b[:min(room, len(b))]...)
	}
	return len(b), nil
}

// receive streams body to <dir>/.tmp-*, hashing it, and syncs it. The file
// is removed again on any error.
func receive(dir string, body io.Reader) (received, error) {
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return received{}, err
	}
	h := sha256.New()
	head := &prefix{n: len(ageHeader)}
	n, err := io.Copy(io.MultiWriter(f, h, head), body)
	if err == nil {
		err = f.Chmod(0o640)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return received{}, err
	}
	return received{
		path:   f.Name(),
		size:   n,
		sha256: hex.EncodeToString(h.Sum(nil)),
		isAge:  string(head.buf) == ageHeader,
	}, nil
}

// errDuplicate: the newest version has this content id already.
var errDuplicate = errors.New("the newest version has this content id")

// errOlder: the newest version's manifest is newer than this one's.
var errOlder = errors.New("a newer manifest is stored")

// errRetired: the id is retired.
var errRetired = errors.New("the id is retired")

// commit stores a received body as the id's next version, under its lock:
// dedupe against the newest version, then the manifest-time order, then the
// next sequence number, the .meta and the version, each linked to a name
// that must not exist, and the directory synced. The temporary file is gone
// afterwards, stored or not.
func commit(dir string, body received, m meta) (int, error) {
	defer os.Remove(body.path)
	unlock, err := lockID(dir)
	if err != nil {
		return 0, err
	}
	defer unlock()
	st, err := scanID(dir)
	if err != nil {
		return 0, err
	}
	if st.retired {
		return 0, errRetired
	}
	if newest, ok := st.newest(); ok {
		nm, err := readMeta(dir, newest.seq)
		if err != nil {
			return 0, err
		}
		if nm.ContentID == m.ContentID {
			return 0, errDuplicate
		}
		mine, _ := parseTime(m.ManifestTime)
		theirs, _ := parseTime(nm.ManifestTime)
		if mine.Before(theirs) {
			return 0, errOlder
		}
	}
	seq := st.maxSeq + 1
	if seq > maxSeq {
		return 0, errors.New("sequence numbers used up")
	}
	m.Seq, m.SHA256, m.Size = seq, body.sha256, body.size
	data, err := json.Marshal(m)
	if err != nil {
		return 0, err
	}
	if err := writeNew(dir, metaPath(dir, seq), append(data, '\n')); err != nil {
		return 0, err
	}
	if err := os.Link(body.path, filepath.Join(dir, fmt.Sprintf("%08d-%s.age", seq, body.sha256))); err != nil {
		return 0, err
	}
	return seq, syncDir(dir)
}

// writeNew writes a file that must not exist yet: a synced temporary file,
// linked to its name.
func writeNew(dir, path string, data []byte) error {
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o640)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

// setRetired makes or removes the id's retired marker, idempotently. The
// directory is made when retiring an id that has none, so it stays retired.
func setRetired(dir string, retired bool) error {
	if retired {
		if err := os.Mkdir(dir, 0o750); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	} else if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unlock, err := lockID(dir)
	if err != nil {
		return err
	}
	defer unlock()
	marker := filepath.Join(dir, "retired")
	if retired {
		f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o640)
		if errors.Is(err, fs.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	} else {
		err := os.Remove(marker)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return syncDir(dir)
}

// freeBytes is the room left on the filesystem that holds dir.
func freeBytes(dir string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

// Prune keeps the newest keep versions of every id, with their .meta files,
// and removes temporary files older than an hour and .meta files left
// without a version. It is the only thing that removes a version; the
// service never does. Run by a timer, never by the service.
func Prune(dataDir string, keep int, now time.Time) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() && idPattern.MatchString(e.Name()) {
			if err := pruneID(filepath.Join(dataDir, e.Name()), keep, now); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", e.Name(), err))
			}
		}
	}
	return errors.Join(errs...)
}

func pruneID(dir string, keep int, now time.Time) error {
	unlock, err := lockID(dir)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := scanID(dir)
	if err != nil {
		return err
	}
	var remove []string
	oldestKept := 0
	if n := len(st.versions); n > keep {
		for _, v := range st.versions[:n-keep] {
			remove = append(remove, v.name)
		}
		oldestKept = st.versions[n-keep].seq
	} else if n > 0 {
		oldestKept = st.versions[0].seq
	}
	kept := map[int]bool{}
	for _, v := range st.versions {
		if v.seq >= oldestKept {
			kept[v.seq] = true
		}
	}
	for _, seq := range st.metas {
		// A .meta whose version is gone; not the newest number, whose
		// version may only be on its way (it is not, under the lock, but a
		// sequence number is never handed out twice either way).
		if !kept[seq] && seq < st.maxSeq {
			remove = append(remove, fmt.Sprintf("%08d.meta", seq))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
				remove = append(remove, e.Name())
			}
		}
	}
	if len(remove) == 0 {
		return nil
	}
	var errs []error
	for _, name := range remove {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	errs = append(errs, syncDir(dir))
	return errors.Join(errs...)
}
