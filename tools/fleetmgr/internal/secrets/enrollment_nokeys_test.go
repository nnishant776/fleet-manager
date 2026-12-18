package secrets

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

const noKeysDoc = "version: 1\nhost: pi\nage_recipient: age1abc\nbundle_recipient: age1pq1def\n"

func TestParseEnrollmentOfAHostWithoutDeployKeys(t *testing.T) {
	e, err := ParseEnrollment(noKeysDoc)
	if err != nil {
		t.Fatal(err)
	}
	if e.DeployKey != "" || e.ConfigKey != "" {
		t.Errorf("deploy keys %q and %q from a file with none", e.DeployKey, e.ConfigKey)
	}
}

func readEnrollmentOf(t *testing.T, doc string) (error, *engine.Ctx, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "pi.enroll")
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(&out, nil), Options: engine.Options{Yes: true},
		Values: map[string]string{}, Stdin: strings.NewReader("")}
	flow := &engine.Flow{Path: []string{"read"}, Inputs: []engine.Input{{Name: "host"}, {Name: "from"}},
		Steps: []engine.Step{ReadEnrollment()}}
	err := engine.RunWith(x, flow, map[string]string{"host": "pi", "from": file})
	return err, x, out.String()
}

func TestReadEnrollmentAcceptsAFileWithoutDeployKeys(t *testing.T) {
	err, x, _ := readEnrollmentOf(t, noKeysDoc)
	if err != nil {
		t.Fatal(err)
	}
	if x.Value("deploy_key") != "" || x.Value("config_key") != "" || x.Value("recipient") != "age1abc" {
		t.Errorf("values: deploy_key=%q config_key=%q recipient=%q", x.Value("deploy_key"), x.Value("config_key"), x.Value("recipient"))
	}
}

func TestReadEnrollmentStillRefusesADeployKeyThatIsNotEd25519(t *testing.T) {
	err, _, out := readEnrollmentOf(t, noKeysDoc+"secrets_deploy_pubkey: ssh-rsa AAAA fleet-secrets@pi\n")
	if err == nil || !strings.Contains(out, "secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key") {
		t.Errorf("got %v\n%s", err, out)
	}
}
