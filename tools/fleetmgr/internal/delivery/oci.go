package delivery

// Delivery through an OCI registry (PR 3 of the OCI delivery plan): the
// address conf.fleet.delivery.url takes, oci://<registry>/<repository>, and
// a small client of the distribution API for what deliver and host check
// need: a manifest by tag, a blob's presence, a blob's upload, a manifest's
// upload. One repository holds every host; the tag is the host's delivery
// id. Each version is an OCI image manifest of the artifact type below, with
// the empty config and one layer, the age file, and three annotations.
//
// The client speaks net/http only. It answers the registry's challenge,
// Bearer (a token from the realm, which must be https:// on the registry's
// own host) or Basic, with the credentials it was given or none; it follows
// no redirect; an upload's Location must stay on the registry. It never
// shows a token or a password. A request that fails in a way that may pass
// (a network error, or a 408, 429, 500, 502, 503 or 504) is sent again, up
// to four tries in all, with waits that grow.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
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

func (self OCIAddress) String() string { return "oci://" + self.Registry + "/" + self.Repository }

// base is where the registry's API is.
func (self OCIAddress) base() string { return "https://" + self.Registry + "/v2/" + self.Repository }

// ManifestURL is where the manifest of a tag is, as the client shows it.
func (self OCIAddress) ManifestURL(tag string) string { return self.base() + "/manifests/" + tag }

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
	sum := sha256.Sum256(data)
	return Descriptor{MediaType: mediaType, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(data))}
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
	sum := sha256.Sum256(body)
	v.Digest, v.Size = "sha256:"+hex.EncodeToString(sum[:]), int64(len(body))
	return v, nil
}

// Registry is a client of one repository at an OCI registry.
type Registry struct {
	Address OCIAddress
	http    *http.Client
	creds   *Credentials
	scope   string
	token   string // the Bearer token, once the registry asked for one
	basic   bool   // the registry asked for Basic

	// OnRetry, when set, is called before each wait between tries.
	OnRetry func(Retry)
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
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r := &Registry{Address: a, http: &c, creds: creds, scope: "repository:" + a.Repository + ":pull"}
	if creds != nil {
		r.scope += ",push"
	}
	return r, nil
}

// RegistryError is an answer the client did not expect.
type RegistryError struct {
	What   string // the request, without credentials: "GET <url>"
	Status int
	Detail string
	Tries  int // when over 1: the tries made before giving up
}

func (self *RegistryError) Error() string {
	s := fmt.Sprintf("%s: the registry answered %d %s", self.What, self.Status, http.StatusText(self.Status))
	if self.Tries > 1 {
		s += fmt.Sprintf(" after %d tries", self.Tries)
	}
	if self.Detail != "" {
		s += ": " + self.Detail
	}
	return s
}

// ErrCredentialsNeeded is a registry asking a client without credentials
// for some: to push, or to read where anonymous reads are not allowed.
var ErrCredentialsNeeded = errors.New("the registry asks for credentials, and none were given")

// unexpected is unexpected for this client: a 401 or 403 to a client
// without credentials is ErrCredentialsNeeded too.
func (self *Registry) unexpected(what string, res *http.Response) error {
	err := unexpected(what, res)
	if self.creds == nil && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
		return fmt.Errorf("%w: %w", ErrCredentialsNeeded, err)
	}
	return err
}

// unexpected is the error for an answer the call does not take: a redirect,
// refused, or another status, with the registry's own error codes when it
// gave any.
func unexpected(what string, res *http.Response) error {
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		where := "elsewhere"
		if u, err := res.Location(); err == nil {
			where = u.Scheme + "://" + u.Host
		}
		return &RegistryError{What: what, Status: res.StatusCode,
			Detail: "a redirect to " + where + ", refused: the registry API needs none for this"}
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var doc struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	var detail []string
	if json.Unmarshal(body, &doc) == nil {
		for _, e := range doc.Errors {
			detail = append(detail, strings.TrimSpace(e.Code+" "+e.Message))
		}
	}
	return &RegistryError{What: what, Status: res.StatusCode, Detail: printable(strings.Join(detail, "; "), 200)}
}

// printable is s with what a terminal would act on taken out, at most n bytes.
func printable(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// do sends one request, answering one challenge: on a 401 the client gets
// what the challenge asks for, and sends the request again. Each sending
// is tried again on a transient failure, as send says.
func (self *Registry) do(ctx context.Context, method, target string, body []byte, header http.Header) (*http.Response, error) {
	what := method + " " + redacted(target)
	for try := 0; ; try++ {
		res, err := self.send(ctx, what, func() (*http.Request, error) {
			var reader io.Reader
			if body != nil {
				reader = bytes.NewReader(body)
			}
			req, err := http.NewRequestWithContext(ctx, method, target, reader)
			if err != nil {
				return nil, err
			}
			for k, vs := range header {
				req.Header[k] = vs
			}
			switch {
			case self.token != "":
				req.Header.Set("Authorization", "Bearer "+self.token)
			case self.basic:
				req.SetBasicAuth(self.creds.Username, self.creds.Password)
			}
			return req, nil
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusUnauthorized || try > 0 {
			return res, nil
		}
		challenges := res.Header.Values("WWW-Authenticate")
		io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		// Without credentials a read may take an anonymous token; a write
		// that is asked for credentials cannot be made.
		if self.creds == nil && method != http.MethodGet && method != http.MethodHead {
			return nil, fmt.Errorf("%s %s: %w", method, redacted(target), ErrCredentialsNeeded)
		}
		if err := self.authenticate(ctx, challenges); err != nil {
			return nil, fmt.Errorf("%s %s: %w", method, redacted(target), err)
		}
	}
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

// transientStatus says whether an answer is one a later try may change.
func transientStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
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

// backoff is the wait after the nth failed try: 1s, 2s, 4s, and up to 20% more.
func backoff(n int) time.Duration {
	d := ociBaseWait << (n - 1)
	return d + time.Duration(rand.Int64N(int64(d)/5+1))
}

func (self *Registry) wait(ctx context.Context, d time.Duration) error {
	if self.sleep != nil {
		return self.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// send builds a request with build, once for each try, and sends it. A
// network error (but not ctx's own end, or a certificate the client
// refuses) and a 408, 429, 500, 502, 503 or 504 are tried again; any other
// answer is returned as it is. When the tries run out, or the registry
// asks for a longer wait than ociMaxRetryAfter, the error says so: a
// *RegistryError for an answer.
func (self *Registry) send(ctx context.Context, what string, build func() (*http.Request, error)) (*http.Response, error) {
	for try := 1; ; try++ {
		req, err := build()
		if err != nil {
			return nil, err
		}
		res, err := self.http.Do(req)
		var cause string
		wait := backoff(try)
		switch {
		case err != nil:
			var ue *url.Error
			if errors.As(err, &ue) {
				err = ue.Err // the URL it holds has the query
			}
			var cv *tls.CertificateVerificationError
			if ctx.Err() != nil || errors.As(err, &cv) {
				return nil, fmt.Errorf("%s: %w", what, err)
			}
			if try == ociTries {
				return nil, fmt.Errorf("%s: %w (after %d tries)", what, err, try)
			}
			cause = err.Error()
		case transientStatus(res.StatusCode):
			after, given := retryAfter(res.Header)
			tooLong := given && after > ociMaxRetryAfter
			if try == ociTries || tooLong {
				rerr := unexpected(what, res).(*RegistryError)
				rerr.Tries = try
				if tooLong {
					rerr.Detail = strings.TrimPrefix(rerr.Detail+"; the registry asked for a wait of "+after.String()+
						", over "+ociMaxRetryAfter.String(), "; ")
				}
				return nil, rerr
			}
			if given {
				wait = after
			}
			io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			cause = strconv.Itoa(res.StatusCode)
		default:
			return res, nil
		}
		if self.OnRetry != nil {
			self.OnRetry(Retry{What: what, Cause: cause, Wait: wait, Try: try, Of: ociTries})
		}
		if err := self.wait(ctx, wait); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
	}
}

// redacted is an address as the client shows it: no query, which may carry
// the registry's upload state.
func redacted(target string) string {
	if u, err := url.Parse(target); err == nil {
		u.RawQuery, u.User = "", nil
		return u.String()
	}
	return "the registry"
}

// challenge is one WWW-Authenticate challenge.
type challenge struct {
	scheme string
	params map[string]string
}

// parseChallenges reads WWW-Authenticate values: schemes, each with its
// auth-params, key=value or key="quoted value".
func parseChallenges(values []string) []challenge {
	var out []challenge
	for _, v := range values {
		s := v
		for {
			s = strings.TrimLeft(s, " \t,")
			if s == "" {
				break
			}
			end := strings.IndexAny(s, " \t,")
			if end < 0 {
				end = len(s)
			}
			c := challenge{scheme: strings.ToLower(s[:end]), params: map[string]string{}}
			s = s[end:]
			for {
				rest := strings.TrimLeft(s, " \t,")
				eq := strings.IndexByte(rest, '=')
				sp := strings.IndexAny(rest, " \t,")
				if rest == "" || eq < 1 || sp >= 0 && sp < eq {
					s = rest
					break
				}
				key := strings.ToLower(rest[:eq])
				rest = rest[eq+1:]
				var val string
				if strings.HasPrefix(rest, `"`) {
					var b strings.Builder
					i := 1
					for ; i < len(rest) && rest[i] != '"'; i++ {
						if rest[i] == '\\' && i+1 < len(rest) {
							i++
						}
						b.WriteByte(rest[i])
					}
					val, rest = b.String(), rest[min(i+1, len(rest)):]
				} else {
					end := strings.IndexAny(rest, " \t,")
					if end < 0 {
						end = len(rest)
					}
					val, rest = rest[:end], rest[end:]
				}
				c.params[key] = val
				s = rest
			}
			out = append(out, c)
		}
	}
	return out
}

// authenticate answers a 401's challenges: a Bearer token from the realm,
// with Basic credentials when the client has any, or Basic itself.
func (self *Registry) authenticate(ctx context.Context, values []string) error {
	var bearer, basic *challenge
	for _, c := range parseChallenges(values) {
		switch c.scheme {
		case "bearer":
			if bearer == nil {
				bearer = &c
			}
		case "basic":
			if basic == nil {
				basic = &c
			}
		}
	}
	switch {
	case bearer != nil:
		return self.fetchToken(ctx, bearer.params["realm"], bearer.params["service"])
	case basic != nil && self.creds == nil:
		return ErrCredentialsNeeded
	case basic != nil:
		if self.basic {
			return errors.New("the registry refused the username and password")
		}
		self.basic = true
		return nil
	}
	return errors.New("the registry asks for credentials in a way this client does not speak")
}

// fetchToken gets a Bearer token for the client's scope from realm, which
// must be https:// on the registry's own host.
func (self *Registry) fetchToken(ctx context.Context, realm, service string) error {
	u, err := url.Parse(realm)
	if err != nil || realm == "" {
		return errors.New("the registry's challenge names no realm")
	}
	if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), self.Address.Host) || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("the registry's token service, %s://%s, is not https:// on %s: refused", u.Scheme, u.Host, self.Address.Host)
	}
	q := u.Query()
	if service != "" {
		q.Set("service", service)
	}
	q.Set("scope", self.scope)
	u.RawQuery = q.Encode()
	what := "GET " + u.Scheme + "://" + u.Host + u.Path
	target := u.String()
	res, err := self.send(ctx, what, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if self.creds != nil {
			req.SetBasicAuth(self.creds.Username, self.creds.Password)
		}
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("asking %s://%s for a token: %w", u.Scheme, u.Host, err)
	}
	if res.StatusCode != http.StatusOK {
		err := self.unexpected(what, res)
		if self.creds != nil && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("%w (the credentials were refused, or do not reach %s)", err, self.scope)
		}
		return err
	}
	defer res.Body.Close()
	var doc struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("%s: the answer holds no token", what)
	}
	tok := doc.Token
	if tok == "" {
		tok = doc.AccessToken
	}
	if tok == "" || strings.ContainsFunc(tok, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return fmt.Errorf("%s: the answer holds no token", what)
	}
	self.token = tok
	return nil
}

// Current reads the manifest under tag: nil when there is none.
func (self *Registry) Current(ctx context.Context, tag string) (*OCIVersion, error) {
	if !ValidID(tag) {
		return nil, fmt.Errorf("%q is not a delivery id", tag)
	}
	target := self.Address.ManifestURL(tag)
	res, err := self.do(ctx, http.MethodGet, target, nil, http.Header{"Accept": {OCIManifestType}})
	if err != nil {
		return nil, err
	}
	switch res.StatusCode {
	case http.StatusNotFound:
		res.Body.Close()
		return nil, nil
	case http.StatusOK:
	default:
		return nil, self.unexpected("GET "+target, res)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxOCIManifest+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", target, err)
	}
	if len(body) > MaxOCIManifest {
		return nil, fmt.Errorf("GET %s: the manifest is over %d bytes", target, MaxOCIManifest)
	}
	v, err := ParseOCIManifest(body)
	if err != nil {
		return nil, fmt.Errorf("the tag %s at %s holds something that is not a fleetmgr delivery: %w", tag, self.Address, err)
	}
	if d := res.Header.Get("Docker-Content-Digest"); d != "" && d != v.Digest {
		return nil, fmt.Errorf("GET %s: the registry names digest %s, and the manifest is %s", target, printable(d, 80), v.Digest)
	}
	return &v, nil
}

// HasBlob says whether the repository has the blob. A redirect answers yes,
// without being followed: the registry sends one only for a blob it holds.
func (self *Registry) HasBlob(ctx context.Context, digest string) (bool, error) {
	if !digestRe.MatchString(digest) {
		return false, fmt.Errorf("%q is not a sha256 digest", digest)
	}
	target := self.Address.base() + "/blobs/" + digest
	res, err := self.do(ctx, http.MethodHead, target, nil, nil)
	if err != nil {
		return false, err
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusTemporaryRedirect, http.StatusFound, http.StatusSeeOther:
		res.Body.Close()
		return true, nil
	case http.StatusNotFound:
		res.Body.Close()
		return false, nil
	}
	return false, self.unexpected("HEAD "+target, res)
}

// PutBlob uploads data, unless the repository has it: a POST that opens an
// upload, then a PUT of the whole to the Location it answers, which must be
// on the registry.
func (self *Registry) PutBlob(ctx context.Context, mediaType string, data []byte) (Descriptor, error) {
	d := DescriptorOf(mediaType, data)
	if has, err := self.HasBlob(ctx, d.Digest); err != nil || has {
		return d, err
	}
	start := self.Address.base() + "/blobs/uploads/"
	res, err := self.do(ctx, http.MethodPost, start, []byte{}, nil)
	if err != nil {
		return d, err
	}
	if res.StatusCode != http.StatusAccepted {
		return d, self.unexpected("POST "+start, res)
	}
	loc := res.Header.Get("Location")
	res.Body.Close()
	target, err := self.onRegistry(start, loc)
	if err != nil {
		return d, fmt.Errorf("POST %s: %w", start, err)
	}
	if target.RawQuery != "" {
		target.RawQuery += "&"
	}
	target.RawQuery += "digest=" + url.QueryEscape(d.Digest)
	res, err = self.do(ctx, http.MethodPut, target.String(), data, http.Header{"Content-Type": {"application/octet-stream"}})
	if err != nil {
		return d, err
	}
	if res.StatusCode != http.StatusCreated {
		return d, self.unexpected("PUT "+redacted(target.String()), res)
	}
	got := res.Header.Get("Docker-Content-Digest")
	res.Body.Close()
	if got != "" && got != d.Digest {
		return d, fmt.Errorf("PUT %s: the registry names digest %s, not %s", redacted(target.String()), printable(got, 80), d.Digest)
	}
	return d, nil
}

// onRegistry resolves an upload's Location against the request it answers:
// it must be https:// on the registry's host and port, where the client's
// credentials may go.
func (self *Registry) onRegistry(from, loc string) (*url.URL, error) {
	if loc == "" {
		return nil, errors.New("the registry gave no Location to upload to")
	}
	base, _ := url.Parse(from)
	u, err := base.Parse(loc)
	if err != nil {
		return nil, errors.New("the registry's upload Location is not an address")
	}
	if u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), self.Address.Host) || portOf(u) != portOf(base) {
		return nil, fmt.Errorf("the upload Location is %s://%s, not on %s: refused", u.Scheme, u.Host, self.Address.Registry)
	}
	u.Fragment = ""
	return u, nil
}

// portOf is the port an https:// address reaches.
func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return "443"
}

// PutManifest uploads a manifest under tag, and returns its digest.
func (self *Registry) PutManifest(ctx context.Context, tag string, body []byte) (string, error) {
	if !ValidID(tag) {
		return "", fmt.Errorf("%q is not a delivery id", tag)
	}
	target := self.Address.ManifestURL(tag)
	res, err := self.do(ctx, http.MethodPut, target, body, http.Header{"Content-Type": {OCIManifestType}})
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusCreated {
		return "", self.unexpected("PUT "+target, res)
	}
	got := res.Header.Get("Docker-Content-Digest")
	res.Body.Close()
	want := DescriptorOf(OCIManifestType, body).Digest
	if got != "" && got != want {
		return "", fmt.Errorf("PUT %s: the registry names digest %s, not %s", target, printable(got, 80), want)
	}
	return want, nil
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
