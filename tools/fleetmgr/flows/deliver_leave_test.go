package flows

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// deliverWith runs fleetmgr deliver on the fixture with nix answering
// settings for the hosts' stores.
func (f *dlFixture) deliverWith(settings string, flags map[string]string) error {
	f.t.Helper()
	f.out.Reset()
	x := f.ctx()
	x.Runner = nixStub{settings}
	x.LookPath = func(tool string) (string, error) {
		if tool == "nix" {
			return "/stub/nix", nil
		}
		return exec.LookPath(tool)
	}
	all := map[string]string{"flake": f.inv, "repo": f.sec}
	for k, v := range flags {
		all[k] = v
	}
	return engine.RunWith(x, Deliver, all)
}

// A host whose definition no longer sets conf.fleet.delivery.url, and which
// has a manifest, gets one last delivery with the manifest's id and store:
// the commit that moves it back to the forge reaches it only so. CI leaves
// it alone. The manifest stays for its window, not renewed for time alone;
// past it, the next run removes it, and later runs skip the host.
func TestAHostLeavingItsStoreGetsALastDelivery(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return f.now }
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	moved := f.commitOn(f.inv, "host/desk1", "desk1 fetches from the forge again")
	tag1, _ := f.originTag()
	none := `{"desk1":null}`

	if err := f.deliverWith(none, map[string]string{"all": "true", "ci": "true"}); err != nil {
		t.Fatalf("CI: %v\n%s", err, f.out)
	}
	if tag, _ := f.originTag(); tag != tag1 || len(s.versions[dlID]) != 1 {
		t.Errorf("CI touched a host leaving its store:\n%s", f.out)
	}

	f.now = f.now.Add(time.Hour)
	if err := f.deliverWith(none, map[string]string{"all": "true", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	v := s.newest(t)
	if want := fmt.Sprintf("desk1: delivered 2 %d, its last: it moves back to the forge", len(v.body)); !strings.Contains(f.out.String(), want) {
		t.Errorf("the last delivery is not reported as %q:\n%s", want, f.out)
	}
	tag2, m := f.originTag()
	if tag2 == tag1 || m.Manifest.Config != moved || m.Manifest.ID != dlID || m.Manifest.Store != s.srv.URL ||
		!m.Manifest.NotAfter.Equal(f.now.Add(14*24*time.Hour)) {
		t.Errorf("the last manifest: %+v", m.Manifest)
	}
	if refs := f.open(v); refs[delivery.ConfigRef] != moved {
		t.Errorf("the last bundle holds %s, not %s", refs[delivery.ConfigRef], moved)
	}

	// The same day, by name, and with --renew: nothing new is signed.
	for _, flags := range []map[string]string{{"host": "desk1"}, {"all": "true", "renew": "true"}} {
		flags["yes"] = "true"
		if err := f.deliverWith(none, flags); err != nil {
			t.Fatalf("%v: %v\n%s", flags, err, f.out)
		}
		if !strings.Contains(f.out.String(), "desk1: unchanged, its last delivery: it moves back to the forge") {
			t.Errorf("%v: not unchanged:\n%s", flags, f.out)
		}
		if tag, _ := f.originTag(); tag != tag2 || len(s.versions[dlID]) != 2 {
			t.Errorf("%v: signed or uploaded anew", flags)
		}
	}

	// Past its window: the manifest goes; then the host has no store.
	f.now = f.now.Add(15 * 24 * time.Hour)
	if err := f.deliverWith(none, map[string]string{"all": "true", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(f.out.String(), "desk1: moved back to the forge, and its manifest delivery/desk1 is removed") {
		t.Errorf("not said:\n%s", f.out)
	}
	if _, err := runGit(f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1"); err == nil {
		t.Error("origin keeps delivery/desk1")
	}
	err := f.deliverWith(none, map[string]string{"host": "desk1", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || !strings.Contains(f.out.String(), "desk1: skipped: it does not deliver through a store") {
		t.Errorf("after: %v\n%s", err, f.out)
	}
	if len(s.versions[dlID]) != 2 {
		t.Error("uploaded after the manifest went")
	}
}
