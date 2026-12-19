package delivery

// Delivery through an OCI registry: the address conf.fleet.delivery.url
// takes, oci://<registry>/<repository>, and a client of the distribution API
// for what deliver and host check need: a manifest by tag, a blob's
// presence, a blob's upload, a manifest's upload. One repository holds every
// host; the tag is the host's delivery id. Each version is an OCI image
// manifest of the artifact type below, with the empty config and one layer,
// the age file, and three annotations.
//
// The client is oras-go's, over a transport of fleetmgr's own. oras-go
// answers the registry's challenge, Bearer or Basic, with the credentials it
// was given or none, and keeps an upload's Location on the registry. The
// transport sends a request only https:// to the registry's own host, so
// credentials and tokens go nowhere else, and sends again one that fails in
// a way that may pass (a network error, or a 408, 429, 500, 502, 503 or
// 504), up to four tries in all, with waits that grow. The client follows
// no redirect, and shows no token or password.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
)

// The artifact's media types and annotations.
const (
	OCIManifestType = "application/vnd.oci.image.manifest.v1+json"
	OCIArtifactType = "application/vnd.fleetmgr.delivery.v1"
	OCIEmptyType    = "application/vnd.oci.empty.v1+json"
	OCILayerType    = "application/vnd.fleetmgr.delivery.v1.age"

	AnnotationContentID    = "dev.fleetmgr.content-id"
	AnnotationManifestTime = "dev.fleetmgr.manifest-time"
	AnnotationSeq          = "dev.fleetmgr.seq"
)

// MaxOCIManifest is the most of a manifest the client reads: 64 KiB.
const MaxOCIManifest = 64 << 10

// ociEmpty is the empty config's content.
var ociEmpty = []byte("{}")

// The forms of an oci:// address: a lower-case registry host, perhaps a
// port, then the repository's path components as OCI's distribution
// specification defines them.
const (
	ociHostPattern = `[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?`
	ociRepoPattern = `[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*`
	// OCIPattern is an oci:// address, unanchored, for patterns that take
	// it beside others.
	OCIPattern = `oci://` + ociHostPattern + `/` + ociRepoPattern
)

var (
	ociRe    = regexp.MustCompile(`^oci://(` + ociHostPattern + `)/(` + ociRepoPattern + `)$`)
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	seqRe    = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
)

// IsOCI says whether a delivery address is an oci:// one, of any form.
func IsOCI(s string) bool { return strings.HasPrefix(s, "oci://") }

// OCIAddress is an oci:// address, read.
type OCIAddress struct {
	Registry   string // host[:port], as written
	Host       string // the host alone
	Repository string
}

// ParseOCI reads an oci://<registry>[:port]/<repository> address, strictly:
// lower case, no trailing slash, no query, nothing to escape.
func ParseOCI(s string) (OCIAddress, error) {
	m := ociRe.FindStringSubmatch(s)
	if m == nil {
		return OCIAddress{}, fmt.Errorf("%q is not an address oci://<registry>/<repository>, in lower case", s)
	}
	a := OCIAddress{Registry: m[1], Host: m[1]}
	a.Repository = s[len("oci://")+len(a.Registry)+1:]
	if h, p, err := net.SplitHostPort(a.Registry); err == nil {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return OCIAddress{}, fmt.Errorf("%q names port %s, which is no port", s, p)
		}
		a.Host = h
	}
	if len(a.Registry)+1+len(a.Repository) > 255 {
		return OCIAddress{}, fmt.Errorf("%q is longer than a registry takes", s)
	}
	return a, nil
}

func (self OCIAddress) String() string {
	return (&url.URL{Scheme: "oci", Host: self.Registry}).JoinPath(self.Repository).String()
}

// ManifestURL is where the manifest of a tag is, as the client shows it.
func (self OCIAddress) ManifestURL(tag string) string {
	return (&url.URL{Scheme: "https", Host: self.Registry}).JoinPath("v2", self.Repository, "manifests", tag).String()
}

// Credentials are what a registry is told to prove who pushes.
type Credentials struct {
	Username, Password string
}

// Descriptor is one blob a manifest names.
type Descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

// DescriptorOf is a blob's descriptor.
func DescriptorOf(mediaType string, data []byte) Descriptor {
	return Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data).String(), Size: int64(len(data))}
}

// ociManifest is an OCI image manifest, as far as a delivery has one.
type ociManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        Descriptor        `json:"config"`
	Layers        []Descriptor      `json:"layers"`
	Annotations   map[string]string `json:"annotations"`
}

// OCIManifest writes the manifest of one delivery: the artifact type, the
// empty config, the age file as its one layer, and the three annotations,
// nothing else.
func OCIManifest(layer Descriptor, contentID string, manifestTime time.Time, seq int64) ([]byte, error) {
	switch {
	case layer.MediaType != OCILayerType || !digestRe.MatchString(layer.Digest) || layer.Size < 1:
		return nil, errors.New("the layer is not an age file's descriptor")
	case !hash64Re.MatchString(contentID):
		return nil, fmt.Errorf("%q is not a content id", contentID)
	case seq < 1 || !seqRe.MatchString(strconv.FormatInt(seq, 10)):
		return nil, fmt.Errorf("%d is not a sequence number", seq)
	}
	return json.Marshal(ociManifest{
		SchemaVersion: 2,
		MediaType:     OCIManifestType,
		ArtifactType:  OCIArtifactType,
		Config:        DescriptorOf(OCIEmptyType, ociEmpty),
		Layers:        []Descriptor{layer},
		Annotations: map[string]string{
			AnnotationContentID:    contentID,
			AnnotationManifestTime: FormatTime(manifestTime),
			AnnotationSeq:          strconv.FormatInt(seq, 10),
		},
	})
}

// OCIVersion is what a registry holds under a host's tag.
type OCIVersion struct {
	Digest       string // the manifest's
	Size         int64  // the manifest's
	Layer        Descriptor
	ContentID    string
	ManifestTime time.Time
	Seq          int64
}

// ParseOCIManifest reads a manifest as a delivery's: the schema, the
// artifact type, the empty config, exactly one layer of the age type with a
// sha256 digest and a size, and the annotations deliver writes.
func ParseOCIManifest(body []byte) (OCIVersion, error) {
	var v OCIVersion
	if len(body) > MaxOCIManifest {
		return v, fmt.Errorf("the manifest is over %d bytes", MaxOCIManifest)
	}
	var m ociManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return v, fmt.Errorf("the manifest is not JSON: %w", err)
	}
	empty := DescriptorOf(OCIEmptyType, ociEmpty)
	switch {
	case m.SchemaVersion != 2 || m.MediaType != OCIManifestType:
		return v, errors.New("it is not an OCI image manifest")
	case m.ArtifactType != OCIArtifactType:
		return v, fmt.Errorf("its artifact type is %q, not %s", m.ArtifactType, OCIArtifactType)
	case m.Config != empty:
		return v, errors.New("its config is not the empty one")
	case len(m.Layers) != 1:
		return v, fmt.Errorf("it has %d layers, not one", len(m.Layers))
	case m.Layers[0].MediaType != OCILayerType || !digestRe.MatchString(m.Layers[0].Digest) || m.Layers[0].Size < 1:
		return v, errors.New("its layer is not an age file with a sha256 digest and a size")
	}
	v.Layer = m.Layers[0]
	v.ContentID = m.Annotations[AnnotationContentID]
	if !hash64Re.MatchString(v.ContentID) {
		return v, errors.New("it names no content id")
	}
	t, err := ParseTime(m.Annotations[AnnotationManifestTime])
	if err != nil {
		return v, fmt.Errorf("its manifest time: %w", err)
	}
	v.ManifestTime = t
	if s := m.Annotations[AnnotationSeq]; seqRe.MatchString(s) {
		v.Seq, _ = strconv.ParseInt(s, 10, 64)
	} else {
		return v, fmt.Errorf("its sequence number %q is not 1 to 18 digits", s)
	}
	v.Digest, v.Size = digest.FromBytes(body).String(), int64(len(body))
	return v, nil
}

// Registry is a client of one repository at an OCI registry.
type Registry struct {
	Address OCIAddress
	// OnRetry, when set, is called before each wait between tries.
	OnRetry func(Retry)

	repo      *remote.Repository
	anonymous bool // given no credentials
	// sleep waits d, or until ctx is done; nil is the real wait. Tests set it.
	sleep func(ctx context.Context, d time.Duration) error
}

// NewRegistry is a client of the repository at address, oci://…. With
// credentials it may push, and sends them only to the registry's own host;
// without, it reads anonymously. It follows no redirect.
func NewRegistry(client *http.Client, address string, creds *Credentials) (*Registry, error) {
	a, err := ParseOCI(address)
	if err != nil {
		return nil, err
	}
	if creds != nil && (creds.Username == "" || creds.Password == "") {
		return nil, errors.New("registry credentials need both a username and a password")
	}
	r := &Registry{Address: a, anonymous: creds == nil}
	c := *client
	c.Transport = &transport{reg: r, base: cmp.Or(client.Transport, http.DefaultTransport)}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// The transport keeps every request on the registry's host, the token
	// service's too, so oras-go's list of addresses a token service must not
	// be on would add only a lookup: the empty list turns it off.
	ac := &auth.Client{Client: &c, Cache: auth.NewCache(), BlockedRealmPrefixes: []netip.Prefix{}}
	if creds != nil {
		ac.Credential = auth.StaticCredential(a.Registry, auth.Credential{Username: creds.Username, Password: creds.Password})
	}
	r.repo = &remote.Repository{
		Client:             ac,
		Reference:          registry.Reference{Registry: a.Registry, Repository: a.Repository},
		MaxMetadataBytes:   MaxOCIManifest,
		ManifestMediaTypes: []string{OCIManifestType},
	}
	return r, nil
}

// RegistryError is an answer the client did not expect.
type RegistryError struct {
	What   string // the request, without credentials or query: "GET <url>"
	Status int
	Errors errcode.Errors // what the registry said of it, if anything
	Note   string         // what the client makes of it, if anything
	Tries  int            // when over 1: the tries made before giving up
}

func (self *RegistryError) Error() string {
	s := fmt.Sprintf("%s: the registry answered %d %s", self.What, self.Status, http.StatusText(self.Status))
	if self.Tries > 1 {
		s += fmt.Sprintf(" after %d tries", self.Tries)
	}
	var said []string
	for _, e := range self.Errors {
		// Without what a terminal would act on, and cut when long.
		m := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, strings.TrimSpace(e.Code+" "+e.Message))
		if len(m) > 200 {
			m = m[:200] + "…"
		}
		said = append(said, m)
	}
	if self.Note != "" {
		said = append(said, self.Note)
	}
	if len(said) > 0 {
		s += ": " + strings.Join(said, "; ")
	}
	return s
}

// ErrCredentialsNeeded is a registry asking a client without credentials
// for some: to push, or to read where anonymous reads are not allowed.
var ErrCredentialsNeeded = errors.New("the registry asks for credentials, and none were given")

// failed is err as the client tells it, what being what it was doing: an
// answer as a *RegistryError, its address without the query; a 401 or 403
// to a client without credentials as ErrCredentialsNeeded too; and a
// request the transport refused or gave up on as the transport says it.
func (self *Registry) failed(what string, err error) error {
	if re, ok := errors.AsType[*RegistryError](err); ok {
		return re
	}
	if er, ok := errors.AsType[*errcode.ErrorResponse](err); ok {
		u := er.URL
		re := &RegistryError{What: er.Method + " " + (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String(),
			Status: er.StatusCode, Errors: er.Errors}
		denied := er.StatusCode == http.StatusUnauthorized || er.StatusCode == http.StatusForbidden
		switch {
		case er.StatusCode >= 300 && er.StatusCode < 400:
			re.Note = "a redirect, refused: the registry API needs none for this"
		case denied && self.anonymous:
			return fmt.Errorf("%w: %w", ErrCredentialsNeeded, re)
		case denied:
			re.Note = "the credentials were refused, or do not reach " + self.Address.Repository
		}
		return re
	}
	if errors.Is(err, auth.ErrBasicCredentialNotFound) {
		return fmt.Errorf("%s: %w", what, ErrCredentialsNeeded)
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// The retry rules: a request that failed in a way that may pass is sent
// again, up to ociTries in all, after 1s, 2s, 4s (each with up to 20%
// more, at random), or after the Retry-After the registry gave, which may
// be at most ociMaxRetryAfter. Every request the client sends is safe to
// repeat.
const (
	ociTries         = 4
	ociBaseWait      = time.Second
	ociMaxRetryAfter = 30 * time.Second
)

// Retry is one wait before another try, as OnRetry gets it.
type Retry struct {
	What  string        // the request: "GET <url>", without credentials or query
	Cause string        // what went wrong: "503", "connection reset by peer"
	Wait  time.Duration // how long until the next try
	Try   int           // the try that failed, from 1
	Of    int           // the tries in all
}

// retryAfter reads a Retry-After, in seconds or as an HTTP date.
func retryAfter(h http.Header) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.ParseUint(v, 10, 31); err == nil {
		return time.Duration(n) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0), true
	}
	return 0, false
}

// transport is how the client's requests go: only https:// to the
// registry's host, and sent again on a failure that may pass.
type transport struct {
	reg  *Registry
	base http.RoundTripper
}

// RoundTrip refuses a request that is not https:// on the registry's host,
// and sends one that is, up to ociTries times: a network error (but not
// ctx's own end, or a certificate the client refuses) and a 408, 429, 500,
// 502, 503 or 504 are tried again, unless the request's body cannot be sent
// twice. A write the registry asks credentials for, from a client without
// any, is ErrCredentialsNeeded. Any other answer is returned as it is. When
// the tries run out, or the registry asks for a longer wait than
// ociMaxRetryAfter, the error says so: a *RegistryError for an answer.
func (self *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	what := req.Method + " " + (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	if u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), self.reg.Address.Host) {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, fmt.Errorf("%s: the address is not https:// on %s: refused", what, self.reg.Address.Host)
	}
	tries := ociTries
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		tries = 1
	}
	ctx := req.Context()
	for try := 1; ; try++ {
		r := req
		if try > 1 {
			r = req.Clone(ctx)
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, fmt.Errorf("%s: %w", what, err)
				}
				r.Body = body
			}
		}
		res, err := self.base.RoundTrip(r)
		// 1s, 2s, 4s, and up to 20% more.
		wait := ociBaseWait << (try - 1)
		wait += rand.N(wait/5 + 1)
		var cause string
		switch {
		case err != nil:
			if _, refused := errors.AsType[*tls.CertificateVerificationError](err); ctx.Err() != nil || refused {
				return nil, fmt.Errorf("%s: %w", what, err)
			}
			if try == tries {
				return nil, fmt.Errorf("%s: %w (after %d tries)", what, err, try)
			}
			cause = err.Error()
		case slices.Contains([]int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}, res.StatusCode):
			after, given := retryAfter(res.Header)
			tooLong := given && after > ociMaxRetryAfter
			if try == tries || tooLong {
				var doc struct{ Errors errcode.Errors }
				json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&doc)
				res.Body.Close()
				rerr := &RegistryError{What: what, Status: res.StatusCode, Errors: doc.Errors, Tries: try}
				if tooLong {
					rerr.Note = "the registry asked for a wait of " + after.String() + ", over " + ociMaxRetryAfter.String()
				}
				return nil, rerr
			}
			if given {
				wait = after
			}
			io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			cause = strconv.Itoa(res.StatusCode)
		case res.StatusCode == http.StatusUnauthorized && self.reg.anonymous &&
			req.Method != http.MethodGet && req.Method != http.MethodHead:
			// A write asked for credentials cannot be made without: no token
			// is asked for it.
			res.Body.Close()
			return nil, fmt.Errorf("%s: %w", what, ErrCredentialsNeeded)
		default:
			return res, nil
		}
		if self.reg.OnRetry != nil {
			self.reg.OnRetry(Retry{What: what, Cause: cause, Wait: wait, Try: try, Of: tries})
		}
		var waited error
		if self.reg.sleep != nil {
			waited = self.reg.sleep(ctx, wait)
		} else {
			t := time.NewTimer(wait)
			select {
			case <-t.C:
			case <-ctx.Done():
				waited = ctx.Err()
			}
			t.Stop()
		}
		if waited != nil {
			return nil, fmt.Errorf("%s: %w", what, waited)
		}
	}
}

// Current reads the manifest under tag: nil when there is none.
func (self *Registry) Current(ctx context.Context, tag string) (*OCIVersion, error) {
	if !ValidID(tag) {
		return nil, fmt.Errorf("%q is not a delivery id", tag)
	}
	what := "GET " + self.Address.ManifestURL(tag)
	desc, rc, err := self.repo.Manifests().FetchReference(ctx, tag)
	if errors.Is(err, errdef.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, self.failed(what, err)
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, MaxOCIManifest+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if len(body) > MaxOCIManifest {
		return nil, fmt.Errorf("%s: the manifest is over %d bytes", what, MaxOCIManifest)
	}
	v, err := ParseOCIManifest(body)
	if err != nil {
		return nil, fmt.Errorf("the tag %s at %s holds something that is not a fleetmgr delivery: %w", tag, self.Address, err)
	}
	if desc.Digest.String() != v.Digest {
		return nil, fmt.Errorf("%s: the registry names digest %s, and the manifest is %s", what, desc.Digest, v.Digest)
	}
	return &v, nil
}

// HasBlob says whether the repository has the blob of the sha256 digest
// sum. A redirect answers yes, without being followed: the registry sends
// one only for a blob it holds.
func (self *Registry) HasBlob(ctx context.Context, sum string) (bool, error) {
	if !digestRe.MatchString(sum) {
		return false, fmt.Errorf("%q is not a sha256 digest", sum)
	}
	target := (&url.URL{Scheme: "https", Host: self.Address.Registry}).JoinPath("v2", self.Address.Repository, "blobs", sum).String()
	what := "HEAD " + target
	req, err := http.NewRequestWithContext(auth.AppendRepositoryScope(ctx, self.repo.Reference, auth.ActionPull), http.MethodHead, target, nil)
	if err != nil {
		return false, err
	}
	res, err := self.repo.Client.Do(req)
	if err != nil {
		return false, self.failed(what, err)
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusTemporaryRedirect, http.StatusFound, http.StatusSeeOther:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, self.failed(what, &errcode.ErrorResponse{Method: http.MethodHead, URL: req.URL, StatusCode: res.StatusCode})
}

// PutBlob uploads data, unless the repository has it.
func (self *Registry) PutBlob(ctx context.Context, mediaType string, data []byte) (Descriptor, error) {
	d := DescriptorOf(mediaType, data)
	if has, err := self.HasBlob(ctx, d.Digest); err != nil || has {
		return d, err
	}
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.Digest(d.Digest), Size: d.Size}
	if err := self.repo.Blobs().Push(ctx, desc, bytes.NewReader(data)); err != nil {
		return d, self.failed("uploading "+d.Digest+" to "+self.Address.String(), err)
	}
	return d, nil
}

// PutManifest uploads a manifest under tag, and returns its digest.
func (self *Registry) PutManifest(ctx context.Context, tag string, body []byte) (string, error) {
	if !ValidID(tag) {
		return "", fmt.Errorf("%q is not a delivery id", tag)
	}
	d := DescriptorOf(OCIManifestType, body)
	desc := ocispec.Descriptor{MediaType: OCIManifestType, Digest: digest.Digest(d.Digest), Size: d.Size}
	if err := self.repo.Manifests().PushReference(ctx, desc, bytes.NewReader(body), tag); err != nil {
		return "", self.failed("PUT "+self.Address.ManifestURL(tag), err)
	}
	return d.Digest, nil
}

// Pushed is what became of a push.
type Pushed struct {
	// Unchanged: the tag holds this content already, and nothing was sent.
	Unchanged bool
	// Behind: the tag holds a version under a newer manifest than this
	// one, and nothing was sent.
	Behind *OCIVersion
	// The new version, when there is one.
	Seq    int64
	Digest string
	Layer  Descriptor
}

// Push delivers sealed, the age file of a bundle with contentID under a
// manifest signed at manifestTime, as the newest version under tag: nothing
// when the tag holds that content already, or a version under a newer
// manifest; otherwise the config and the layer, then the manifest, its
// sequence number one more than the version's there.
func (self *Registry) Push(ctx context.Context, tag string, sealed []byte, contentID string, manifestTime time.Time) (Pushed, error) {
	var p Pushed
	cur, err := self.Current(ctx, tag)
	if err != nil {
		return p, err
	}
	seq := int64(1)
	if cur != nil {
		switch {
		case cur.ContentID == contentID:
			p.Unchanged = true
			return p, nil
		case manifestTime.Before(cur.ManifestTime):
			p.Behind = cur
			return p, nil
		}
		seq = cur.Seq + 1
	}
	if _, err := self.PutBlob(ctx, OCIEmptyType, ociEmpty); err != nil {
		return p, err
	}
	if p.Layer, err = self.PutBlob(ctx, OCILayerType, sealed); err != nil {
		return p, err
	}
	body, err := OCIManifest(p.Layer, contentID, manifestTime, seq)
	if err != nil {
		return p, err
	}
	if p.Digest, err = self.PutManifest(ctx, tag, body); err != nil {
		return p, err
	}
	p.Seq = seq
	return p, nil
}
