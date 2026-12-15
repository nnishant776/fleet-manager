package flows

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// The install VM test with delivery (tests/fleet/install-delivery.nix) runs
// fleetmgr host new with these answers and --delivery, and installs desk1
// from what it writes; the installer gets the system built from this file.
func TestTheDeliveryInstallTestHostIsTheGoldenOne(t *testing.T) {
	f := machineFacts{
		Host: "desk1", Platform: "x86_64-linux", Boot: "uefi", Loader: "systemd-boot", Backend: "networkd",
		Timezone: "Europe/Berlin", Locale: "en_US.UTF-8", StateVersion: "26.05", Role: "minimal", MachineType: "vm",
		Accounts: []machineAccount{{Name: "alice", Full: "Alice Liddell", Privileged: true, Keys: true}},
	}
	s := fleetSettings{
		RepoURL:     "ssh://git@forge/var/lib/forge/inventory.git",
		SecretsURL:  "ssh://git@forge/var/lib/forge/secrets.git",
		SignersPath: signersFrom("config/hosts"),
		DeliveryURL: "oci://acme.test/example-org/fleet-delivery",
		DeliveryID:  "0123456789abcdef0123456789abcdef",
	}
	files := laidOut(t, "desk1", newHostFiles(f, newHostDisk{Device: "/dev/nvme0n1", Encrypt: true}, s))
	checkGoldenIn(t, "testdata/install-delivery", "desk1", files)
	// The same host without a store is the install test's, line for line
	// but for the delivery block.
	plain, err := os.ReadFile("testdata/install/config/hosts/desk1/conf.nix")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"      # It takes its configuration and secrets from this store, as one file",
		"      # encrypted to it, instead of from the forge; its deploy keys stay.",
		"      delivery = {",
		`        url = "oci://acme.test/example-org/fleet-delivery";`,
		`        id = "0123456789abcdef0123456789abcdef";`,
		"      };",
	}
	if extra := extraLines(string(files["conf.nix"]), string(plain)); strings.Join(extra, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a store, conf.nix differs from the one without in more than conf.fleet.delivery:\n%s", strings.Join(extra, "\n"))
	}
	if other, _ := os.ReadFile("testdata/install/config/hosts/desk1/default.nix"); string(other) != string(files["default.nix"]) {
		t.Error("with a store, default.nix differs from the one without")
	}
}

// extraLines are the lines of a that b does not have, b being a with lines
// taken out.
func extraLines(a, b string) []string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	var extra []string
	j := 0
	for _, l := range al {
		if j < len(bl) && l == bl[j] {
			j++
			continue
		}
		extra = append(extra, l)
	}
	if j < len(bl) {
		extra = append(extra, "(missing: "+bl[j]+")")
	}
	return extra
}

// What fleetmgr writes, writtenDelivery reads back, from whichever file of
// the folder sets it; without a store there is nothing to read.
func TestWrittenDeliveryReadsWhatFleetmgrWrites(t *testing.T) {
	f := goldenFacts("desk1", nil)
	d := newHostDisk{Device: "/dev/vda"}
	if _, _, ok := writtenDelivery(newHostFiles(f, d, goldenSettings)); ok {
		t.Error("read a store from files without one")
	}
	if strings.Contains(string(newHostFiles(f, d, goldenSettings)["conf.nix"]), "delivery") {
		t.Error("a host without a store has a delivery block")
	}
	s := goldenSettings
	s.DeliveryURL, s.DeliveryID = "https://store.example.org:8443/fleet", dlID
	for name, files := range map[string]map[string][]byte{
		"host new":   newHostFiles(f, d, s),
		"host adopt": skeletonFiles(f, s),
		"by hand": {"default.nix": []byte("{ ... }:\n{\n  conf.fleet.delivery.url = \"" + s.DeliveryURL + "\";\n" +
			"  conf.fleet.delivery.id = lib.mkDefault \"" + dlID + "\";\n}\n")},
		"host enroll": {"default.nix": newHostFiles(f, d, goldenSettings)["conf.nix"], "delivery.nix": []byte(deliveryModule("desk1", s.DeliveryURL, dlID))},
	} {
		url, id, ok := writtenDelivery(files)
		if !ok || url != s.DeliveryURL || id != dlID {
			t.Errorf("%s: read %q %q %v", name, url, id, ok)
		}
	}
}

func TestDeliveryURLPatternTakesABaseAddressOnly(t *testing.T) {
	re := regexp.MustCompile(deliveryURLPattern)
	for _, good := range []string{"https://store.example.org", "https://store.example.org:8443", "https://acme.test/fleet/",
		"oci://ghcr.io/example-org/fleet-delivery", "oci://registry.example.org:5000/fleet", "oci://192.0.2.10/a/b_c"} {
		if !re.MatchString(good) {
			t.Errorf("refused %s", good)
		}
	}
	for _, bad := range []string{"http://store.example.org", "https://store.example.org/?x=1", "https://Store", "https://a\"b",
		"https://store.example.org/${x}", "https://store.example.org /x", "https://",
		"oci://GHCR.io/example-org/x", "oci://ghcr.io/Example-Org/x", "oci://ghcr.io/x/../y", "oci://ghcr.io/x?y=1", "oci://ghcr.io/x/",
		"oci://ghcr.io", "oci://ghcr.io/", "oci://user@ghcr.io/x", "oci://ghcr.io/x#y", "oci://ghcr.io/x\"y", "http://ghcr.io/x", "oci:/ghcr.io/x"} {
		if re.MatchString(bad) {
			t.Errorf("took %s", bad)
		}
	}
}

func TestNewDeliveryIDIsRandomHex(t *testing.T) {
	a, err := newDeliveryID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newDeliveryID()
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(a) || a == b {
		t.Errorf("%q, then %q", a, b)
	}
}

// deliveryChosen keeps one id for the run: --delivery-id, or a new one made
// once.
func TestDeliveryChosenMakesOneIDARun(t *testing.T) {
	x, _, _ := newFakeCtx(nil)
	if url, id, err := deliveryChosen(x); err != nil || url != "" || id != "" || x.Value("delivery_id") != "" {
		t.Fatalf("without --delivery: %q %q %v", url, id, err)
	}
	x.Values["delivery"] = "https://store.example.org"
	_, id, err := deliveryChosen(x)
	if err != nil || id == "" {
		t.Fatal(err)
	}
	if _, again, _ := deliveryChosen(x); again != id {
		t.Errorf("a second id %s after %s", again, id)
	}
	x, _, _ = newFakeCtx(nil)
	x.Values["delivery"], x.Values["delivery-id"] = "https://store.example.org", dlID
	if _, id, _ := deliveryChosen(x); id != dlID || x.Value("delivery_url") != "https://store.example.org" {
		t.Errorf("--delivery-id gives %s", id)
	}
}

// A folder an earlier run wrote says whether the host has a store; a run
// must say the same.
func TestSettleWrittenDelivery(t *testing.T) {
	dir := t.TempDir()
	f, d := goldenFacts("desk1", nil), newHostDisk{Device: "/dev/vda"}
	plain := filepath.Join(dir, "plain")
	if err := writeHostFolder(plain, newHostFiles(f, d, goldenSettings)); err != nil {
		t.Fatal(err)
	}
	s := goldenSettings
	s.DeliveryURL, s.DeliveryID = "https://store.example.org", dlID
	stored := filepath.Join(dir, "stored")
	if err := writeHostFolder(stored, newHostFiles(f, d, s)); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for name, c := range map[string]struct {
		file, delivery, id, want string
	}{
		"no store, none asked":  {plain, "", "", ""},
		"a store, the same":     {stored, "https://store.example.org", "", ""},
		"a store, its id":       {stored, "https://store.example.org", dlID, ""},
		"no store, one asked":   {plain, "https://store.example.org", "", "asks for one"},
		"a store, none asked":   {stored, "", "", "run this again with --delivery https://store.example.org"},
		"a store, another":      {stored, "https://other.example.org", "", "not https://other.example.org"},
		"a store, another id":   {stored, "https://store.example.org", strings.Repeat("f", 32), "the id " + dlID},
		"no folder, none asked": {missing, "", "", ""},
		"no folder, one asked":  {missing, "https://store.example.org", "", "no such folder"},
	} {
		x, _, _ := newFakeCtx(nil)
		x.Values["delivery"], x.Values["delivery-id"] = c.delivery, c.id
		err := settleWrittenDelivery(x, c.file)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		case c.want == "" && c.delivery != "" && (x.Value("delivery_url") != c.delivery || x.Value("delivery_id") != dlID):
			t.Errorf("%s: took %q %q", name, x.Value("delivery_url"), x.Value("delivery_id"))
		case c.want == "" && x.Value("delivery_known") != "true":
			t.Errorf("%s: install prep is left to ask nix", name)
		}
	}
}

func TestDeliveryModuleSetsTheOptions(t *testing.T) {
	doc := deliveryModule("laptop3", "https://store.example.org", dlID)
	for _, want := range []string{"{ ... }:\n{\n  conf.fleet.delivery = {\n", "    url = \"https://store.example.org\";\n", "    id = \"" + dlID + "\";\n"} {
		if !strings.Contains(doc, want) {
			t.Errorf("delivery.nix lacks %q:\n%s", want, doc)
		}
	}
}

// Without --delivery, the steps of delivery are not even listed, in any of
// the three commands; with it, they are, in their places.
func TestDeliveryStepsAreListedOnlyWithDelivery(t *testing.T) {
	for _, f := range []*engine.Flow{HostNew, HostEnroll, HostAdopt} {
		for _, with := range []bool{false, true} {
			x, _, _ := newFakeCtx(nil)
			x.Values["adopt_case"] = "machine"
			if with {
				x.Values["delivery"] = "https://store.example.org"
			}
			var listed []string
			for _, s := range f.Steps {
				if s.Hide == nil || !s.Hide(x) {
					listed = append(listed, s.Title)
				}
			}
			all := strings.Join(listed, "\n")
			deliver := strings.Index(all, "Deliver {{.host}} through its store")
			if !with {
				if deliver >= 0 || strings.Contains(all, "store into the inventory") {
					t.Errorf("%s without --delivery lists:\n%s", strings.Join(f.Path, " "), all)
				}
				continue
			}
			if deliver < 0 {
				t.Errorf("%s with --delivery does not deliver:\n%s", strings.Join(f.Path, " "), all)
				continue
			}
			// After the secrets are pushed, before any switch.
			push := strings.LastIndex(all[:deliver], "Push ")
			if push < 0 || strings.Contains(all[:deliver], "Try the new system") {
				t.Errorf("%s delivers out of order:\n%s", strings.Join(f.Path, " "), all)
			}
		}
	}
	for _, s := range HostEnroll.Steps {
		if strings.Contains(s.Title, "store into the inventory") {
			return
		}
	}
	t.Error("host enroll --delivery does not write the store into the inventory")
}

// host-retire, for a host that took deliveries: the manifest goes from
// origin, then the id is retired at the store, signed; store revive undoes
// that.
func TestRetireRemovesTheManifestAndRetiresTheID(t *testing.T) {
	needTools(t, "age", "age-keygen")
	f := newDLFixture(t)
	s := newStandIn(t, filepath.Join(f.inv, "fleet", "allowed_signers"))
	withStore(t, s.srv)
	deliveryNow = func() time.Time { return time.Now().UTC().Truncate(time.Second) }
	if err := f.deliver(s, map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	retire := &engine.Flow{Path: []string{"retire"}, Inputs: []engine.Input{{Name: "host"}, inventoryInput},
		Steps: []engine.Step{retireDeliveryTagStep, retireDeliveryIDStep, retireDeliveryRotateStep}}
	f.out.Reset()
	if err := engine.RunWith(f.ctx(), retire, map[string]string{"host": "desk1", "inventory": f.inv}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	if out, err := runGit(f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1"); err == nil {
		t.Errorf("origin keeps delivery/desk1: %s", out)
	}
	if !s.retired[dlID] {
		t.Errorf("the id is not retired: %v", s.log)
	}
	if n := len(s.strings); n == 0 || !strings.HasPrefix(s.strings[n-1], "fleet-store-v1\nPOST\n127.0.0.1\n/v1/retire/"+dlID+"\n-\n-\n-\n") {
		t.Errorf("the retire was not signed as the Interfaces say: %q", s.strings)
	}
	if !strings.Contains(f.out.String(), "Its last file from "+s.srv.URL+" stays on its disk") {
		t.Errorf("the last file is not listed to rotate:\n%s", f.out)
	}
	if _, err := runGit(f.inv, "rev-parse", "-q", "--verify", "refs/fleet/delivery/desk1"); err == nil {
		t.Error("the copy of the manifest is kept after the retire")
	}
	// Again: nothing to do, and said so.
	f.out.Reset()
	if err := engine.RunWith(f.ctx(), retire, map[string]string{"host": "desk1", "inventory": f.inv}); err != nil ||
		!strings.Contains(f.out.String(), "it took no deliveries") {
		t.Errorf("a second retire: %v\n%s", err, f.out)
	}
	// Revived, by the host's settings in the inventory.
	f.out.Reset()
	x := f.ctx()
	x.Runner = nixStub{`{"desk1":{"url":"` + s.srv.URL + `","id":"` + dlID + `","windowDays":14,"secretsUrl":null}}`}
	if err := engine.RunWith(x, &engine.Flow{Path: []string{"revive"}, Inputs: StoreRevive.Inputs, Steps: StoreRevive.Steps},
		map[string]string{"host": "desk1", "flake": f.inv}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, s.log)
	}
	if s.retired[dlID] {
		t.Error("the id is still retired")
	}
}

func runGit(dir string, args ...string) (string, error) {
	x, _, _ := newFakeCtx(nil)
	x.Runner = engine.Exec{}
	return engine.Silently(x, nil, "git", append([]string{"-C", dir}, args...)...)
}
