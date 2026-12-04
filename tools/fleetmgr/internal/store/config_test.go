package store

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

const exampleConfig = `{
  "hostname": "store.example.org",
  "data_dir": "/var/lib/fleetmgr-store",
  "signers_file": "/etc/fleetmgr-store/store_signers",
  "ci_principals": ["ci"],
  "oidc": {
    "repository_id": "123456789",
    "repository_owner_id": "987654321",
    "workflow_ref": "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main"
  }
}`

func TestConfigDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte(exampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.OIDC
	// No environment is a valid configuration, and no default is made up for it.
	if o.Issuer != GitHubIssuer || o.Audience != "fleet-store:store.example.org" || o.Ref != "refs/heads/main" || o.Environment != "" {
		t.Fatalf("oidc defaults %+v", o)
	}
	l := cfg.Limits
	if l.MaxBodyBytes != 32<<20 || l.MinFreeBytes != 2<<30 || l.CIMaxVersions != 50 || l.CIMaxBytes != 1<<30 || l.PerMinute != 60 || l.UnverifiedPerMinute != 10 {
		t.Fatalf("limits %+v", l)
	}
	if cfg.PruneKeep != 20 || cfg.SSHKeygen != "ssh-keygen" {
		t.Fatalf("config %+v", cfg)
	}
	unknown := strings.Replace(exampleConfig, `"oidc": {`, `"oidc": null, "x": {`, 1)
	if _, err := ParseConfig([]byte(unknown)); err == nil {
		t.Fatal("an unknown key: accepted")
	}
}

func TestConfigEnvironment(t *testing.T) {
	set := func(env string) string {
		return strings.Replace(exampleConfig, `"repository_id"`, `"environment": `+env+`, "repository_id"`, 1)
	}
	cfg, err := ParseConfig([]byte(set(`"delivery"`)))
	if err != nil || cfg.OIDC.Environment != "delivery" {
		t.Fatalf("a pinned environment: %v, %+v", err, cfg)
	}
	for name, env := range map[string]string{"null": `null`, "empty": `""`} {
		cfg, err := ParseConfig([]byte(set(env)))
		if err != nil || cfg.OIDC.Environment != "" {
			t.Errorf("%s: %v, %+v", name, err, cfg)
		}
	}
	for name, env := range map[string]string{"a space": `"de livery"`, "a slash": `"a/b"`, "too long": `"` + strings.Repeat("a", 256) + `"`} {
		if _, err := ParseConfig([]byte(set(env))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestConfigRefusals(t *testing.T) {
	for name, change := range map[string][2]string{
		"unknown key":           {`"hostname"`, `"hostnme": "x", "hostname"`},
		"misspelt limit":        {`"ci_principals"`, `"limits": {"max_body": 1}, "ci_principals"`},
		"hostname with port":    {`store.example.org"`, `store.example.org:8443"`},
		"hostname uppercase":    {`"store.example.org"`, `"Store.example.org"`},
		"relative data dir":     {`"/var/lib/fleetmgr-store"`, `"var/lib/fleetmgr-store"`},
		"unclean signers":       {`/etc/fleetmgr-store/store_signers`, `/etc/../etc/store_signers`},
		"ci principal pattern":  {`["ci"]`, `["*"]`},
		"http issuer":           {`"repository_id"`, `"issuer": "http://token.example.org", "repository_id"`},
		"issuer trailing slash": {`"repository_id"`, `"issuer": "https://token.actions.githubusercontent.com/", "repository_id"`},
		"repository by name":    {`"123456789"`, `"example-org/inventory"`},
		"owner missing":         {`"repository_owner_id": "987654321",`, ``},
		"workflow on dev":       {`deliver.yml@refs/heads/main`, `deliver.yml@refs/heads/dev`},
		"workflow not a path":   {`example-org/inventory/.github/workflows/deliver.yml`, `deliver.yml`},
		"negative limit":        {`"ci_principals"`, `"limits": {"per_minute": -1}, "ci_principals"`},
		"two values":            {`}` + "\n" + `}`, `}` + "\n" + `} {}`},
	} {
		text := strings.Replace(exampleConfig, change[0], change[1], 1)
		if text == exampleConfig {
			t.Fatalf("%s: the change does not apply", name)
		}
		if _, err := ParseConfig([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestListener(t *testing.T) {
	cfg := &Config{Listen: "127.0.0.1:0"}
	// Sockets for another process are not this one's.
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()+1))
	t.Setenv("LISTEN_FDS", "1")
	l, err := Listener(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.Addr().(*net.TCPAddr); !ok {
		t.Fatalf("listener %v", l.Addr())
	}
	l.Close()
	if os.Getenv("LISTEN_FDS") != "" {
		t.Fatal("LISTEN_FDS is left for children")
	}
	// This process, but two sockets: refused.
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	t.Setenv("LISTEN_FDS", "2")
	if _, err := Listener(cfg); err == nil {
		t.Fatal("two sockets: accepted")
	}
	if _, err := Listener(&Config{}); err == nil {
		t.Fatal("no socket and no address: accepted")
	}
}
