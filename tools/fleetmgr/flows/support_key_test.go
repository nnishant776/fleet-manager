package flows

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	supportOldBlob = "AAAAC3NzaC1lZDI1NTE5AAAAIOldOldOldOldOldOldOldOldOldOldOldOldOldOldOl"
	supportNewLine = `from="192.0.2.0/24" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet`
)

// On a host whose folder lists support's keys, the new key is added there,
// committed, pushed and published before the host syncs with the old key,
// and the old one is taken out only once the new one logs in.
func TestSupportKeyRotationInOrder(t *testing.T) {
	def := "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 " + supportOldBlob + " admin@old\"\n  ];\n}\n"
	var e *hostSetEnv
	e = newHostSetEnv(t, def, func(string, string) optionInfo {
		d := e.read("default.nix")
		var items []string
		if strings.Contains(d, supportOldBlob) {
			items = append(items, "ssh-ed25519 "+supportOldBlob+" admin@old")
		}
		if strings.Contains(d, "IAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx") {
			items = append(items, supportNewLine)
		}
		v, _ := json.Marshal(items)
		return optionInfo{Exists: true, Type: "listOf", Elem: "str", Prio: 100, Files: []string{"config/hosts/laptop1/default.nix"},
			Defined: true, HasValue: true, Value: v}
	})
	dir := t.TempDir()
	oldKey, newKey := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	if err := os.WriteFile(oldKey+".pub", []byte("ssh-ed25519 "+supportOldBlob+" admin@laptop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "ssh-keygen":
			keygen(s)
			return engine.Result{}, nil
		case s.Name == "ssh" && strings.Contains(args, "-i "+newKey) && strings.HasSuffix(args, "sudo -n id -u"):
			return engine.Result{Stdout: "0\n"}, nil
		case s.Name == "ssh" && strings.Contains(args, "-i "+oldKey) && strings.HasSuffix(args, " true"):
			return engine.Result{Code: 255}, errors.New("exited with code 255")
		case s.Name == "ssh":
			return engine.Result{}, nil
		case s.Name == "nix" && strings.HasSuffix(args, "conf.fleet.support.keysFromSecrets"):
			return engine.Result{Stdout: "false"}, nil
		case s.Name == "nix" && strings.Contains(args, "c.config.conf.fleet.delivery or null"):
			return engine.Result{Stdout: `{"laptop1":null}`}, nil
		}
		return e.respond(s)
	})
	err := engine.RunWith(x, SupportKeyRotate, map[string]string{
		"host": "laptop1", "flake": e.inv, "old-key": oldKey, "new-key": newKey, "from": "192.0.2.0/24",
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"ssh-keygen -t ed25519-sk -O resident -O verify-required",
		"commit -q -m 'feat(hosts): laptop1, a new support key'",
		"push origin HEAD:refs/heads/main",
		"-i "+oldKey+" support@laptop1 'sudo -n systemctl start config-auto-update'",
		"-i "+newKey+" support@laptop1 'sudo -n id -u'",
		"commit -q -m 'feat(hosts): laptop1, the old support key removed'",
		"push origin HEAD:refs/heads/main",
		"-i "+newKey+" support@laptop1 'sudo -n systemctl start config-auto-update'",
		"-i "+oldKey+" support@laptop1 true",
	)
	for _, s := range fake.Ran {
		if s.Name == "ssh" && !strings.Contains(s.String(), "IdentityAgent=none") {
			t.Errorf("an ssh offered agent keys: %s", s)
		}
	}
	d := e.read("default.nix")
	if strings.Contains(d, supportOldBlob) || !strings.Contains(d, `"from=\"192.0.2.0/24\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet"`) {
		t.Errorf("default.nix:\n%s", d)
	}
	if !strings.Contains(out.String(), "✓ the old key is refused") {
		t.Errorf("output:\n%s", out)
	}
}
