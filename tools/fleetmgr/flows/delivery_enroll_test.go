package flows

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// fleetDeliveryURL is the fleet's registry in these tests, lib.mkFleet's
// deliveryUrl.
const fleetDeliveryURL = "oci://ghcr.io/example-org/fleet"

// The install VM test with delivery (tests/fleet/install-delivery.nix) runs
// fleetmgr host new with these answers, in an inventory whose lib.mkFleet
// sets deliveryUrl, and installs desk1 from what it writes; the installer
// gets the system built from this file. desk1 takes the fleet's registry:
// its conf.nix sets its id alone.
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

		DeliveryInherited: true,
	}
	files := laidOut(t, "desk1", newHostFiles(f, newHostDisk{Device: "/dev/nvme0n1", Encrypt: true}, s))
	checkGoldenIn(t, "testdata/install-delivery", "desk1", files)
	// The same host without a registry is the install test's, line for line
	// but for the delivery block.
	plain, err := os.ReadFile("testdata/install/config/hosts/desk1/conf.nix")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"      # It takes its configuration and secrets from the fleet's registry,",
		"      # deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,",
		"      # instead of from the forge, and needs no deploy keys: this is its id there.",
		"      delivery = {",
		`        id = "0123456789abcdef0123456789abcdef";`,
		"      };",
	}
	if extra := extraLines(string(files["conf.nix"]), string(plain)); strings.Join(extra, "\n") != strings.Join(want, "\n") {
		t.Errorf("with a registry, conf.nix differs from the one without in more than conf.fleet.delivery:\n%s", strings.Join(extra, "\n"))
	}
	if other, _ := os.ReadFile("testdata/install/config/hosts/desk1/default.nix"); string(other) != string(files["default.nix"]) {
		t.Error("with a registry, default.nix differs from the one without")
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
// the folder sets it; without a registry there is nothing to read. Files
// that set the id alone give the fleet's registry.
func TestWrittenDeliveryReadsWhatFleetmgrWrites(t *testing.T) {
	f := goldenFacts("desk1", nil)
	d := newHostDisk{Device: "/dev/vda"}
	if _, _, ok := writtenDelivery(newHostFiles(f, d, goldenSettings), fleetDeliveryURL); ok {
		t.Error("read a registry from files without one")
	}
	if strings.Contains(string(newHostFiles(f, d, goldenSettings)["conf.nix"]), "delivery") {
		t.Error("a host without a registry has a delivery block")
	}
	s := goldenSettings
	s.DeliveryURL, s.DeliveryID = "oci://registry.example.org:8443/fleet", dlID
	for name, files := range map[string]map[string][]byte{
		"host new":   newHostFiles(f, d, s),
		"host adopt": skeletonFiles(f, s),
		"by hand": {"default.nix": []byte("{ ... }:\n{\n  conf.fleet.delivery.url = \"" + s.DeliveryURL + "\";\n" +
			"  conf.fleet.delivery.id = lib.mkDefault \"" + dlID + "\";\n}\n")},
		"host enroll": {"default.nix": newHostFiles(f, d, goldenSettings)["conf.nix"], "delivery.nix": []byte(deliveryModule("desk1", s.DeliveryURL, dlID, false))},
	} {
		url, id, ok := writtenDelivery(files, fleetDeliveryURL)
		if !ok || url != s.DeliveryURL || id != dlID {
			t.Errorf("%s: read %q %q %v", name, url, id, ok)
		}
	}
	s.DeliveryURL, s.DeliveryInherited = fleetDeliveryURL, true
	for name, files := range map[string]map[string][]byte{
		"host new":    newHostFiles(f, d, s),
		"host adopt":  skeletonFiles(f, s),
		"host enroll": {"default.nix": newHostFiles(f, d, goldenSettings)["conf.nix"], "delivery.nix": []byte(deliveryModule("desk1", fleetDeliveryURL, dlID, true))},
	} {
		if strings.Contains(string(files["conf.nix"])+string(files["default.nix"])+string(files["delivery.nix"]), "url = \"oci:") {
			t.Errorf("%s: the fleet's registry is written into the host's files", name)
		}
		url, id, ok := writtenDelivery(files, fleetDeliveryURL)
		if !ok || url != fleetDeliveryURL || id != dlID {
			t.Errorf("%s, the fleet's registry: read %q %q %v", name, url, id, ok)
		}
		if url, _, ok := writtenDelivery(files, ""); !ok || url != "" {
			t.Errorf("%s, without a fleet registry: read %q %v", name, url, ok)
		}
	}
}

func TestDeliveryURLPatternTakesARegistryAddressOnly(t *testing.T) {
	re := regexp.MustCompile(deliveryURLPattern)
	for _, good := range []string{"oci://ghcr.io/example-org/fleet-delivery", "oci://registry.example.org:5000/fleet", "oci://192.0.2.10/a/b_c"} {
		if !re.MatchString(good) {
			t.Errorf("refused %s", good)
		}
	}
	for _, bad := range []string{"https://registry.example.org", "http://registry.example.org", "https://", "oci://GHCR.io/example-org/x", "oci://ghcr.io/Example-Org/x", "oci://ghcr.io/x/../y", "oci://ghcr.io/x?y=1", "oci://ghcr.io/x/",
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
	x.Values["forge"] = "true"
	if url, id, err := deliveryChosen(x); err != nil || url != "" || id != "" || x.Value("delivery_id") != "" {
		t.Fatalf("with --forge: %q %q %v", url, id, err)
	}
	x, _, _ = newFakeCtx(nil)
	x.Values["delivery"] = "oci://registry.example.org/fleet"
	_, id, err := deliveryChosen(x)
	if err != nil || id == "" {
		t.Fatal(err)
	}
	if _, again, _ := deliveryChosen(x); again != id {
		t.Errorf("a second id %s after %s", again, id)
	}
	x, _, _ = newFakeCtx(nil)
	x.Values["delivery"], x.Values["delivery-id"] = "oci://registry.example.org/fleet", dlID
	if _, id, _ := deliveryChosen(x); id != dlID || x.Value("delivery_url") != "oci://registry.example.org/fleet" {
		t.Errorf("--delivery-id gives %s", id)
	}
}

// Without --delivery the host gets the fleet's registry, which its files
// then leave out; a run with neither stops, and says what to do.
func TestDeliveryChosenDefaultsToTheFleetsRegistry(t *testing.T) {
	for name, c := range map[string]struct {
		delivery, fleet, url string
		inherited            bool
	}{
		"the fleet's":            {"", fleetDeliveryURL, fleetDeliveryURL, true},
		"--delivery, the same":   {fleetDeliveryURL, fleetDeliveryURL, fleetDeliveryURL, true},
		"--delivery, another":    {"oci://registry.example.org/fleet", fleetDeliveryURL, "oci://registry.example.org/fleet", false},
		"--delivery, none there": {"oci://registry.example.org/fleet", "", "oci://registry.example.org/fleet", false},
	} {
		x, _, _ := newFakeCtx(nil)
		x.Values["delivery"], engine.State[invLayout](x).fleetDelivery = c.delivery, c.fleet
		url, id, err := deliveryChosen(x)
		if err != nil || url != c.url || id == "" || x.Value("delivery_inherited") != fmt.Sprint(c.inherited) {
			t.Errorf("%s: %q %q %v, inherited %s", name, url, id, err, x.Value("delivery_inherited"))
		}
	}
	x, _, _ := newFakeCtx(nil)
	_, _, err := deliveryChosen(x)
	for _, want := range []string{"deliveryUrl", "--delivery", "--forge"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("with neither registry: %v, want %q", err, want)
		}
	}
	if x.Value("delivery_url") != "" || x.Value("delivery_id") != "" {
		t.Error("with neither registry, it settled one")
	}
}

// A folder an earlier run wrote says whether the host has a registry; a run
// must say the same.
func TestSettleWrittenDelivery(t *testing.T) {
	dir := t.TempDir()
	f, d := goldenFacts("desk1", nil), newHostDisk{Device: "/dev/vda"}
	plain := filepath.Join(dir, "plain")
	if err := writeHostFolder(plain, newHostFiles(f, d, goldenSettings)); err != nil {
		t.Fatal(err)
	}
	s := goldenSettings
	s.DeliveryURL, s.DeliveryID = "oci://registry.example.org/fleet", dlID
	stored := filepath.Join(dir, "stored")
	if err := writeHostFolder(stored, newHostFiles(f, d, s)); err != nil {
		t.Fatal(err)
	}
	s.DeliveryURL, s.DeliveryInherited = fleetDeliveryURL, true
	inherits := filepath.Join(dir, "inherits")
	if err := writeHostFolder(inherits, newHostFiles(f, d, s)); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	const other = "oci://other.example.org/fleet"
	for name, c := range map[string]struct {
		file, delivery, id, fleet string
		forge                     bool
		want                      string
	}{
		"no registry, --forge":               {plain, "", "", fleetDeliveryURL, true, ""},
		"no registry, the fleet's":           {plain, "", "", fleetDeliveryURL, false, "run this again with --forge"},
		"no registry, one asked":             {plain, "oci://registry.example.org/fleet", "", "", false, "run this again with --forge"},
		"a registry, the same":               {stored, "oci://registry.example.org/fleet", "", "", false, ""},
		"a registry, its id":                 {stored, "oci://registry.example.org/fleet", dlID, fleetDeliveryURL, false, ""},
		"a registry, none asked":             {stored, "", "", "", false, "run this again with --delivery oci://registry.example.org/fleet"},
		"a registry, the fleet's another":    {stored, "", "", fleetDeliveryURL, false, "run this again with --delivery oci://registry.example.org/fleet"},
		"a registry, another":                {stored, other, "", "", false, "not " + other},
		"a registry, another id":             {stored, "oci://registry.example.org/fleet", strings.Repeat("f", 32), "", false, "the id " + dlID},
		"a registry, --forge":                {stored, "", "", "", true, "without --forge"},
		"the fleet's, none asked":            {inherits, "", "", fleetDeliveryURL, false, ""},
		"the fleet's, named":                 {inherits, fleetDeliveryURL, "", fleetDeliveryURL, false, ""},
		"the fleet's, another asked":         {inherits, other, "", fleetDeliveryURL, false, "not " + other},
		"the fleet's, none in the inventory": {inherits, "", "", "", false, "sets no deliveryUrl"},
		"no folder, --forge":                 {missing, "", "", "", true, ""},
		"no folder, the fleet's":             {missing, "", "", fleetDeliveryURL, false, "no such folder"},
	} {
		x, _, _ := newFakeCtx(nil)
		x.Values["delivery"], x.Values["delivery-id"], engine.State[invLayout](x).fleetDelivery = c.delivery, c.id, c.fleet
		x.Values["forge"] = fmt.Sprint(c.forge)
		err := settleWrittenDelivery(x, c.file)
		url := c.delivery
		if url == "" && !c.forge {
			url = c.fleet
		}
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", name, err, c.want)
		case c.want == "" && !c.forge && (x.Value("delivery_url") != url || x.Value("delivery_id") != dlID):
			t.Errorf("%s: took %q %q", name, x.Value("delivery_url"), x.Value("delivery_id"))
		case c.want == "" && c.forge && x.Value("delivery_url") != "":
			t.Errorf("%s: took %q with --forge", name, x.Value("delivery_url"))
		case c.want == "" && x.Value("delivery_known") != "true":
			t.Errorf("%s: install prep is left to ask nix", name)
		}
	}
}

func TestDeliveryModuleSetsTheOptions(t *testing.T) {
	doc := deliveryModule("laptop3", "oci://registry.example.org/fleet", dlID, false)
	for _, want := range []string{"{ ... }:\n{\n  conf.fleet.delivery = {\n", "    url = \"oci://registry.example.org/fleet\";\n", "    id = \"" + dlID + "\";\n"} {
		if !strings.Contains(doc, want) {
			t.Errorf("delivery.nix lacks %q:\n%s", want, doc)
		}
	}
	// The fleet's registry: the id alone, and the comment says where the url is.
	doc = deliveryModule("laptop3", fleetDeliveryURL, dlID, true)
	if !strings.Contains(doc, "{ ... }:\n{\n  conf.fleet.delivery.id = \""+dlID+"\";\n}\n") || strings.Contains(doc, "url =") ||
		!strings.Contains(doc, "deliveryUrl in the inventory's lib.mkFleet") {
		t.Errorf("delivery.nix for the fleet's registry:\n%s", doc)
	}
	if _, err := nixedit.Parse([]byte(doc)); err != nil {
		t.Error(err)
	}
}

// With --forge, the steps of delivery are not even listed, in any of the
// three commands; without it, with --delivery or not, they are, in their
// places.
func TestDeliveryStepsAreLeftOutOnlyWithForge(t *testing.T) {
	for _, f := range []*engine.Flow{HostNew, HostEnroll, HostAdopt} {
		for _, with := range []bool{false, true} {
			x, _, _ := newFakeCtx(nil)
			x.Values["forge"] = fmt.Sprint(!with)
			var listed []string
			for _, s := range f.Steps {
				if s.Hide == nil || !s.Hide(x) {
					listed = append(listed, s.Title)
				}
			}
			all := strings.Join(listed, "\n")
			deliver := strings.Index(all, "Deliver {{.host}} through its registry")
			if !with {
				if deliver >= 0 || strings.Contains(all, "registry into the inventory") {
					t.Errorf("%s with --forge lists:\n%s", strings.Join(f.Path, " "), all)
				}
				continue
			}
			if deliver < 0 {
				t.Errorf("%s without --forge does not deliver:\n%s", strings.Join(f.Path, " "), all)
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
		if strings.Contains(s.Title, "registry into the inventory") {
			return
		}
	}
	t.Error("host enroll does not write the registry into the inventory")
}

// host-retire, for a host that took deliveries: the manifest goes from
// origin, and the registry's tag stays, which is said.
func TestRetireRemovesTheManifestAndLeavesTheRegistryTag(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	retire := &engine.Flow{Path: []string{"retire"}, Inputs: []engine.Input{{Name: "host"}, inventoryInput},
		Steps: []engine.Step{retireDeliveryTagStep, retireDeliveryIDStep, retireDeliveryRotateStep}}
	f.out.Reset()
	n := len(o.reg.Log())
	if err := engine.RunWith(f.ctx(), retire, map[string]string{"host": "desk1", "inventory": f.inv}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	if out, err := runGit(f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1"); err == nil {
		t.Errorf("origin keeps delivery/desk1: %s", out)
	}
	if got := o.reg.Log()[n:]; len(got) != 0 {
		t.Errorf("the retire sent %v", got)
	}
	if !strings.Contains(flat(f.out.String()), "fleetmgr registry prune deletes the version when it is older than twice the longest manifest window") {
		t.Errorf("the registry's tag is not said to stay:\n%s", f.out)
	}
	if !strings.Contains(f.out.String(), "Its last file from "+o.reg.Address()+" stays on its disk") {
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
}

func runGit(dir string, args ...string) (string, error) {
	x, _, _ := newFakeCtx(nil)
	x.Runner = engine.Exec{}
	return engine.Silently(x, nil, "git", append([]string{"-C", dir}, args...)...)
}

// A dry run of the retire leaves the manifest on origin and the copy kept here.
func TestADryRunOfRetireChangesNothing(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	retire := &engine.Flow{Path: []string{"retire"}, Inputs: []engine.Input{{Name: "host"}, inventoryInput},
		Steps: []engine.Step{retireDeliveryTagStep, retireDeliveryIDStep, retireDeliveryRotateStep}}
	refs := f.git(f.inv, "for-each-ref", "refs/fleet")
	x := f.ctx()
	x.Options.DryRun = true
	if err := engine.RunWith(x, retire, map[string]string{"host": "desk1", "inventory": f.inv}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if _, err := runGit(f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1"); err != nil {
		t.Errorf("a dry run deleted delivery/desk1 on origin:\n%s", f.out)
	}
	if got := f.git(f.inv, "for-each-ref", "refs/fleet"); got != refs {
		t.Errorf("a dry run changed the refs:\nbefore:\n%s\nafter:\n%s", refs, got)
	}
}
