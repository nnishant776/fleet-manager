package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery/ocitest"
)

func TestParseOCITakesTheRepositoryGrammarOnly(t *testing.T) {
	for addr, want := range map[string]OCIAddress{
		"oci://ghcr.io/example-org/fleet-delivery":     {"ghcr.io", "ghcr.io", "example-org/fleet-delivery"},
		"oci://registry.example.org:5000/fleet":        {"registry.example.org:5000", "registry.example.org", "fleet"},
		"oci://192.0.2.10:443/a/b-c/d__e/f.g/h--i_j":   {"192.0.2.10:443", "192.0.2.10", "a/b-c/d__e/f.g/h--i_j"},
		"oci://localhost/x":                            {"localhost", "localhost", "x"},
		"oci://a-b.example.org/org/repo-name.delivery": {"a-b.example.org", "a-b.example.org", "org/repo-name.delivery"},
	} {
		got, err := ParseOCI(addr)
		if err != nil || got != want || got.String() != addr {
			t.Errorf("%s: %+v %v", addr, got, err)
		}
	}
	for _, bad := range []string{
		"https://ghcr.io/example-org/fleet-delivery", "http://ghcr.io/x", "oci:ghcr.io/x", "OCI://ghcr.io/x",
		"oci://GHCR.io/x", "oci://ghcr.io/Example-Org/x", "oci://ghcr.io/x/../y", "oci://ghcr.io/../x", "oci://ghcr.io/x/./y",
		"oci://ghcr.io/x?y=1", "oci://ghcr.io/x#y", "oci://ghcr.io/x/", "oci://ghcr.io", "oci://ghcr.io/", "oci://ghcr.io//x",
		"oci://ghcr.io:0/x", "oci://ghcr.io:70000/x", "oci://ghcr.io:/x", "oci://user@ghcr.io/x", "oci://user:pw@ghcr.io/x",
		"oci://ghcr.io/x y", "oci://ghcr.io/x\n", "oci://-ghcr.io/x", "oci://ghcr-.io/x", "oci://ghcr..io/x", "oci://.ghcr.io/x",
		"oci://ghcr.io/a..b", "oci://ghcr.io/a___b", "oci://ghcr.io/-a", "oci://ghcr.io/a-", "oci://ghcr.io/a/${x}",
		"oci://[::1]/x", "oci://ghcr.io/" + strings.Repeat("a", 250),
	} {
		if a, err := ParseOCI(bad); err == nil {
			t.Errorf("took %q as %+v", bad, a)
		}
	}
}

// The manifest is exactly the artifact: the type, the empty config, one
// layer, and the three annotations, nothing else.
func TestOCIManifestIsExactlyTheArtifact(t *testing.T) {
	layer := DescriptorOf(OCILayerType, []byte("age-encryption.org/v1\n..."))
	cid := strings.Repeat("c", 64)
	when := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	body, err := OCIManifest(layer, cid, when, 7)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
		`"artifactType":"application/vnd.fleetmgr.delivery.v1",` +
		`"config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},` +
		`"layers":[{"mediaType":"application/vnd.fleetmgr.delivery.v1.age","digest":"` + layer.Digest + `","size":` + "25" + `}],` +
		`"annotations":{"dev.fleetmgr.content-id":"` + cid + `","dev.fleetmgr.manifest-time":"2026-12-15T10:00:00Z","dev.fleetmgr.seq":"7"}}`
	if string(body) != want {
		t.Errorf("manifest\n%s\nwant\n%s", body, want)
	}
	v, err := ParseOCIManifest(body)
	if err != nil || v.Seq != 7 || v.ContentID != cid || !v.ManifestTime.Equal(when) || v.Layer != layer ||
		v.Digest != DescriptorOf(OCIManifestType, body).Digest || v.Size != int64(len(body)) {
		t.Errorf("read back %+v %v", v, err)
	}
	for name, bad := range map[string]func(*ociManifest){
		"two layers":         func(m *ociManifest) { m.Layers = append(m.Layers, m.Layers[0]) },
		"no layer":           func(m *ociManifest) { m.Layers = nil },
		"another layer type": func(m *ociManifest) { m.Layers[0].MediaType = "application/octet-stream" },
		"a sha512 layer":     func(m *ociManifest) { m.Layers[0].Digest = "sha512:" + strings.Repeat("a", 128) },
		"an empty layer":     func(m *ociManifest) { m.Layers[0].Size = 0 },
		"another artifact":   func(m *ociManifest) { m.ArtifactType = "application/vnd.example" },
		"another config":     func(m *ociManifest) { m.Config.Size = 3 },
		"a docker manifest":  func(m *ociManifest) { m.MediaType = "application/vnd.docker.distribution.manifest.v2+json" },
		"schema 1":           func(m *ociManifest) { m.SchemaVersion = 1 },
		"no content id":      func(m *ociManifest) { delete(m.Annotations, AnnotationContentID) },
		"a time in a zone":   func(m *ociManifest) { m.Annotations[AnnotationManifestTime] = "2026-12-15T10:00:00+01:00" },
		"seq 0":              func(m *ociManifest) { m.Annotations[AnnotationSeq] = "0" },
		"seq of 19 digits":   func(m *ociManifest) { m.Annotations[AnnotationSeq] = strings.Repeat("1", 19) },
	} {
		var m ociManifest
		json.Unmarshal(body, &m)
		bad(&m)
		b, _ := json.Marshal(m)
		if _, err := ParseOCIManifest(b); err == nil {
			t.Errorf("%s: read as a delivery", name)
		}
	}
	big := append([]byte(strings.TrimSuffix(string(body), "}")+`,"x":"`), []byte(strings.Repeat("x", MaxOCIManifest))...)
	if _, err := ParseOCIManifest(append(big, '"', '}')); err == nil {
		t.Error("read a manifest over 64 KiB")
	}
	if _, err := OCIManifest(layer, "abc", when, 1); err == nil {
		t.Error("wrote a manifest with no content id")
	}
}

func TestParseChallenges(t *testing.T) {
	got := parseChallenges([]string{
		`Bearer realm="https://ghcr.io/token",service="ghcr.io",scope="repository:example-org/x:pull"`,
		`Basic realm="a \"quoted\" realm", Bearer realm=https://r.example.org/t`,
	})
	if len(got) != 3 || got[0].scheme != "bearer" || got[0].params["realm"] != "https://ghcr.io/token" ||
		got[0].params["service"] != "ghcr.io" || got[0].params["scope"] != "repository:example-org/x:pull" ||
		got[1].scheme != "basic" || got[1].params["realm"] != `a "quoted" realm` ||
		got[2].scheme != "bearer" || got[2].params["realm"] != "https://r.example.org/t" {
		t.Errorf("%+v", got)
	}
}

func newPusher(t *testing.T, reg *ocitest.Registry, creds *Credentials) *Registry {
	t.Helper()
	c, err := NewRegistry(reg.Srv.Client(), reg.Address(), creds)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var maint = &Credentials{Username: "maintainer", Password: "s3cret-password"}

// A push puts the config and the layer, then the manifest with the next
// sequence number; the same content is unchanged, an older manifest behind.
func TestPushDeliversUnchangedAndBehind(t *testing.T) {
	for _, basic := range []bool{false, true} {
		reg := ocitest.New(t, "example-org/fleet-delivery")
		reg.Users["maintainer"] = maint.Password
		reg.Basic = basic
		c := newPusher(t, reg, maint)
		ctx := context.Background()
		t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		cid1, cid2 := strings.Repeat("1", 64), strings.Repeat("2", 64)
		if cur, err := c.Current(ctx, id); err != nil || cur != nil {
			t.Fatalf("basic %v: a fresh tag: %+v %v", basic, cur, err)
		}
		p, err := c.Push(ctx, id, []byte("age-encryption.org/v1\nfirst"), cid1, t0)
		if err != nil || p.Seq != 1 || p.Unchanged || p.Behind != nil {
			t.Fatalf("basic %v: first push %+v %v\n%v", basic, p, err, reg.Log())
		}
		vs := reg.Versions(id)
		if len(vs) != 1 || vs[0].Seq != 1 || vs[0].ContentID != cid1 || vs[0].ManifestTime != "2026-12-15T10:00:00Z" ||
			vs[0].Identity != "maintainer" || string(reg.Blob(vs[0].Layer)) != "age-encryption.org/v1\nfirst" {
			t.Errorf("basic %v: versions %+v", basic, vs)
		}
		if p, err := c.Push(ctx, id, []byte("age-encryption.org/v1\nagain"), cid1, t0.Add(time.Hour)); err != nil || !p.Unchanged {
			t.Errorf("basic %v: the same content: %+v %v", basic, p, err)
		}
		p, err = c.Push(ctx, id, []byte("age-encryption.org/v1\nsecond"), cid2, t0.Add(time.Hour))
		if err != nil || p.Seq != 2 {
			t.Fatalf("basic %v: second push %+v %v", basic, p, err)
		}
		if p, err := c.Push(ctx, id, []byte("age-encryption.org/v1\nold"), strings.Repeat("3", 64), t0); err != nil ||
			p.Behind == nil || p.Behind.Seq != 2 {
			t.Errorf("basic %v: an older manifest: %+v %v", basic, p, err)
		}
		if n := len(reg.Versions(id)); n != 2 {
			t.Errorf("basic %v: %d versions", basic, n)
		}
		// The empty config went up once; the HEAD found it the second time.
		posts := 0
		for _, l := range reg.Log() {
			if strings.HasPrefix(l, "POST ") && strings.HasSuffix(l, "[authorized]") {
				posts++
			}
		}
		if posts != 3 {
			t.Errorf("basic %v: %d uploads opened, want 3 (the config once, two layers)\n%v", basic, posts, reg.Log())
		}
		cur, err := c.Current(ctx, id)
		if err != nil || cur.Seq != 2 || cur.ContentID != cid2 || cur.Layer.Digest != DescriptorOf(OCILayerType, []byte("age-encryption.org/v1\nsecond")).Digest {
			t.Errorf("basic %v: current %+v %v", basic, cur, err)
		}
	}
}

// Without credentials the client reads, as anyone may, and cannot push.
func TestAnonymousReadsAndCannotPush(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.Users["maintainer"] = maint.Password
	ctx := context.Background()
	if _, err := newPusher(t, reg, maint).Push(ctx, id, []byte("age-encryption.org/v1\nx"), strings.Repeat("1", 64), time.Now()); err != nil {
		t.Fatal(err)
	}
	anon := newPusher(t, reg, nil)
	if cur, err := anon.Current(ctx, id); err != nil || cur == nil || cur.Seq != 1 {
		t.Errorf("anonymous read: %+v %v", cur, err)
	}
	if _, err := anon.Push(ctx, id, []byte("age-encryption.org/v1\ny"), strings.Repeat("2", 64), time.Now()); !errors.Is(err, ErrCredentialsNeeded) {
		t.Errorf("pushed without credentials, or did not say it needs them: %v", err)
	}
	wrong := newPusher(t, reg, &Credentials{Username: "maintainer", Password: "not-it"})
	_, err := wrong.Push(ctx, id, []byte("age-encryption.org/v1\ny"), strings.Repeat("2", 64), time.Now())
	if err == nil || strings.Contains(err.Error(), "not-it") {
		t.Errorf("wrong credentials: %v", err)
	}
	reg.Basic = true
	if _, err := newPusher(t, reg, nil).Current(ctx, id); err != nil {
		t.Errorf("a Basic registry that lets anyone pull: %v", err)
	}
	reg.AnonymousPull = false
	if _, err := newPusher(t, reg, nil).Current(ctx, id); !errors.Is(err, ErrCredentialsNeeded) {
		t.Errorf("a Basic registry that wants credentials: %v", err)
	}
}

// A registry that asks for nothing takes a push from a client without
// credentials; its upload Location may be absolute, on its own host, as
// Distribution's is.
func TestAnOpenRegistryTakesAPushWithoutCredentials(t *testing.T) {
	ctx := context.Background()
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.Open = true
	reg.Location = func(own string) string { return reg.Srv.URL + own }
	c := newPusher(t, reg, nil)
	p, err := c.Push(ctx, id, []byte("age-encryption.org/v1\nx"), strings.Repeat("1", 64), time.Now())
	if err != nil || p.Seq != 1 {
		t.Fatalf("%+v %v\n%v", p, err, reg.Log())
	}
	p, err = c.Push(ctx, id, []byte("age-encryption.org/v1\ny"), strings.Repeat("2", 64), time.Now())
	if err != nil || p.Seq != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, l := range reg.Log() {
		if strings.HasSuffix(l, "[authorized]") || strings.HasPrefix(l, "GET /token") {
			t.Errorf("sent %s to a registry that asks for nothing", l)
		}
	}
	// A 404 for a repository it does not know is no version yet.
	if cur, err := newPusher(t, reg, nil).Current(ctx, strings.Repeat("f", 32)); err != nil || cur != nil {
		t.Errorf("an unknown tag: %+v %v", cur, err)
	}
	other, _ := NewRegistry(reg.Srv.Client(), "oci://"+reg.Host()+"/example-org/other", nil)
	if cur, err := other.Current(ctx, id); err != nil || cur != nil {
		t.Errorf("an unknown repository: %+v %v", cur, err)
	}
}

// What the client refuses: a token service elsewhere or over http, an
// upload Location elsewhere, a redirect on an API call. Nothing is sent
// where it is refused, and no secret is in what it says.
func TestTheClientRefuses(t *testing.T) {
	ctx := context.Background()
	push := func(reg *ocitest.Registry) error {
		_, err := newPusher(t, reg, maint).Push(ctx, id, []byte("age-encryption.org/v1\nx"), strings.Repeat("1", 64), time.Now())
		return err
	}
	cases := map[string]struct {
		set  func(*ocitest.Registry)
		want string
	}{
		"a realm on another host": {func(r *ocitest.Registry) {
			r.Realm = strings.Replace(r.Srv.URL, "127.0.0.1", "localhost", 1) + "/token"
		}, "is not https:// on 127.0.0.1"},
		"an http:// realm": {func(r *ocitest.Registry) {
			r.Realm = strings.Replace(r.Srv.URL, "https://", "http://", 1) + "/token"
		}, "is not https:// on 127.0.0.1"},
		"an upload Location on another host": {func(r *ocitest.Registry) {
			r.Location = func(own string) string { return "https://localhost:" + strings.Split(r.Host(), ":")[1] + own }
		}, "not on 127.0.0.1"},
		"an upload Location over http": {func(r *ocitest.Registry) {
			r.Location = func(own string) string { return "http://" + r.Host() + own }
		}, "not on 127.0.0.1"},
		"an upload Location on another port": {func(r *ocitest.Registry) {
			r.Location = func(own string) string { return "https://127.0.0.1:1" + own }
		}, "not on 127.0.0.1"},
		"a redirect on an API call": {func(r *ocitest.Registry) { r.RedirectManifests = true }, "redirect"},
	}
	for name, c := range cases {
		reg := ocitest.New(t, "example-org/fleet-delivery")
		reg.Users["maintainer"] = maint.Password
		c.set(reg)
		err := push(reg)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), maint.Password) || strings.Contains(err.Error(), "tok-") {
			t.Errorf("%s: a secret in %q", name, err)
		}
		for _, l := range reg.Log() {
			if strings.HasPrefix(l, "GET /token") && reg.Realm != "" || strings.Contains(l, "/elsewhere") ||
				strings.HasPrefix(l, "PUT /v2/example-org/fleet-delivery/blobs/uploads/") {
				t.Errorf("%s: sent %s", name, l)
			}
		}
		if len(reg.Versions(id)) != 0 {
			t.Errorf("%s: pushed", name)
		}
	}
	var re *RegistryError
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.RedirectManifests = true
	if _, err := newPusher(t, reg, nil).Current(ctx, id); !errors.As(err, &re) || re.Status != http.StatusTemporaryRedirect {
		t.Errorf("an anonymous read redirected: %v", err)
	}
}

// What a registry holds under a tag must be a delivery.
func TestCurrentRefusesWhatIsNoDelivery(t *testing.T) {
	ctx := context.Background()
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.Put(id, []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{},"layers":[]}`))
	if _, err := newPusher(t, reg, nil).Current(ctx, id); err == nil || !strings.Contains(err.Error(), "not a fleetmgr delivery") {
		t.Errorf("an image: %v", err)
	}
	if _, err := newPusher(t, reg, nil).Current(ctx, "../x"); err == nil {
		t.Error("took a tag that is not an id")
	}
}

func TestNewRegistryTakesOCIAddressesOnly(t *testing.T) {
	for _, bad := range []string{"https://registry.example.org", "oci://Registry.example.org/x", "oci://registry.example.org/x?y"} {
		if _, err := NewRegistry(http.DefaultClient, bad, nil); err == nil {
			t.Errorf("took %s", bad)
		}
	}
	if _, err := NewRegistry(http.DefaultClient, "oci://registry.example.org/x", &Credentials{Username: "u"}); err == nil {
		t.Error("took credentials without a password")
	}
}

// retrying is a client whose waits are recorded, not slept.
func retrying(t *testing.T, reg *ocitest.Registry, creds *Credentials) (*Registry, *[]time.Duration, *[]Retry) {
	t.Helper()
	c := newPusher(t, reg, creds)
	var waits []time.Duration
	var notes []Retry
	c.sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return ctx.Err()
	}
	c.OnRetry = func(r Retry) { notes = append(notes, r) }
	return c, &waits, &notes
}

func pushOnce(c *Registry) error {
	_, err := c.Push(context.Background(), id, []byte("age-encryption.org/v1\nx"), strings.Repeat("1", 64), time.Now())
	return err
}

// near checks a wait: the base, and up to 20% more.
func near(got, base time.Duration) bool { return got >= base && got <= base+base/5 }

func TestRetryTwice503ThenPushSucceeds(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.Users["maintainer"] = maint.Password
	reg.FailNext("/blobs/uploads/", http.StatusServiceUnavailable, "", 2)
	c, waits, notes := retrying(t, reg, maint)
	if err := pushOnce(c); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 2 || !near((*waits)[0], time.Second) || !near((*waits)[1], 2*time.Second) {
		t.Errorf("waits %v", *waits)
	}
	if len(*notes) != 2 || (*notes)[1].Cause != "503" || (*notes)[1].Try != 2 || (*notes)[1].Of != 4 || (*notes)[1].Wait != (*waits)[1] {
		t.Errorf("notes %+v", *notes)
	}
	if len(reg.Versions(id)) != 1 {
		t.Error("not pushed")
	}
}

func TestRetryAfterIsKeptUpToThirtySeconds(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/manifests/", http.StatusTooManyRequests, "3", 1)
	c, waits, _ := retrying(t, reg, nil)
	if cur, err := c.Current(context.Background(), id); err != nil || cur != nil {
		t.Fatal(cur, err)
	}
	if len(*waits) != 1 || (*waits)[0] != 3*time.Second {
		t.Errorf("waits %v", *waits)
	}

	reg = ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/manifests/", http.StatusTooManyRequests, "120", 1)
	c, waits, _ = retrying(t, reg, nil)
	_, err := c.Current(context.Background(), id)
	var re *RegistryError
	if !errors.As(err, &re) || re.Status != 429 || len(*waits) != 0 || reg.Count("GET /v2/") != 1 {
		t.Errorf("%v, waits %v, requests %v", err, *waits, reg.Log())
	}
	if !strings.Contains(err.Error(), "over 30s") {
		t.Error(err)
	}
}

func TestRetryGivesUpAfterFourTries(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/manifests/", http.StatusServiceUnavailable, "", 10)
	c, waits, _ := retrying(t, reg, nil)
	_, err := c.Current(context.Background(), id)
	var re *RegistryError
	if !errors.As(err, &re) || re.Status != 503 || !strings.Contains(err.Error(), "after 4 tries") {
		t.Fatal(err)
	}
	if n := reg.Count("GET /v2/"); n != 4 || len(*waits) != 3 || !near((*waits)[2], 4*time.Second) {
		t.Errorf("%d requests, waits %v", n, *waits)
	}
}

func TestRetryLeavesOtherAnswersAlone(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusTeapot} {
		reg := ocitest.New(t, "example-org/fleet-delivery")
		reg.FailNext("/manifests/", status, "", 5)
		c, waits, _ := retrying(t, reg, nil)
		_, err := c.Current(context.Background(), id)
		if status != http.StatusNotFound && err == nil || reg.Count("GET /v2/") != 1 || len(*waits) != 0 {
			t.Errorf("%d: %v, %d requests", status, err, reg.Count("GET /v2/"))
		}
	}
}

func TestRetryWaitEndsWithTheContext(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/manifests/", http.StatusServiceUnavailable, "", 10)
	c := newPusher(t, reg, nil)
	ctx, cancel := context.WithCancel(context.Background())
	c.OnRetry = func(Retry) { cancel() }
	start := time.Now()
	_, err := c.Current(ctx, id) // the real sleeper: 1s, cut short
	if !errors.Is(err, context.Canceled) || time.Since(start) > 500*time.Millisecond {
		t.Errorf("%v after %v", err, time.Since(start))
	}
	if reg.Count("GET /v2/") != 1 {
		t.Error(reg.Log())
	}
}

func TestRetryAfterADroppedConnection(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.DropNext("/manifests/", 1)
	c, waits, notes := retrying(t, reg, nil)
	if cur, err := c.Current(context.Background(), id); err != nil || cur != nil {
		t.Fatal(cur, err)
	}
	if len(*waits) != 1 || len(*notes) != 1 || (*notes)[0].Cause == "" || strings.Contains((*notes)[0].Cause, "127.0.0.1") {
		t.Errorf("%v %+v", *waits, *notes)
	}
}

func TestRetryTheTokenRequest(t *testing.T) {
	reg := ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/token", http.StatusServiceUnavailable, "", 2)
	c, waits, _ := retrying(t, reg, nil)
	if _, err := c.Current(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 2 || reg.Count("GET /token") != 3 {
		t.Errorf("waits %v, %v", *waits, reg.Log())
	}

	reg = ocitest.New(t, "example-org/fleet-delivery")
	reg.FailNext("/token", http.StatusServiceUnavailable, "", 10)
	c, _, _ = retrying(t, reg, nil)
	_, err := c.Current(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), "after 4 tries") || reg.Count("GET /token") != 4 {
		t.Errorf("%v, %v", err, reg.Log())
	}
}
