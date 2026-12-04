package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Config is the store's configuration, a JSON file given with -config. The
// NixOS module (services.fleetmgr-store) writes it. Unknown keys are an
// error, so a misspelt limit is never silently the default.
//
//	{
//	  "hostname": "store.example.org",
//	  "data_dir": "/var/lib/fleetmgr-store",
//	  "signers_file": "/etc/fleetmgr-store/store_signers",
//	  "ci_principals": ["ci"],
//	  "ssh_keygen": "/run/current-system/sw/bin/ssh-keygen",
//	  "listen": "127.0.0.1:8080",
//	  "prune_keep": 20,
//	  "oidc": {
//	    "issuer": "https://token.actions.githubusercontent.com",
//	    "audience": "fleet-store:store.example.org",
//	    "repository_id": "123456789",
//	    "repository_owner_id": "987654321",
//	    "workflow_ref": "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main",
//	    "ref": "refs/heads/main",
//	    "environment": "delivery"
//	  },
//	  "limits": {
//	    "max_body_bytes": 33554432,
//	    "min_free_bytes": 2147483648,
//	    "ci_max_versions": 50,
//	    "ci_max_bytes": 1073741824,
//	    "per_minute": 60,
//	    "unverified_per_minute": 10
//	  }
//	}
//
// listen is used only when systemd passes no socket; "unix:/path" listens on
// a Unix socket. oidc is null or missing when CI uploads with no token (a
// forge without OIDC signs as a ci principal instead). oidc.environment is
// missing or empty for a repository with no Actions environments (a private
// one on GitHub's free plan): the token must then carry none. Every limit
// that is 0 or missing takes the default shown.
type Config struct {
	Hostname     string      `json:"hostname"`
	DataDir      string      `json:"data_dir"`
	SignersFile  string      `json:"signers_file"`
	CIPrincipals []string    `json:"ci_principals"`
	SSHKeygen    string      `json:"ssh_keygen"`
	Listen       string      `json:"listen"`
	PruneKeep    int         `json:"prune_keep"`
	OIDC         *OIDCConfig `json:"oidc"`
	Limits       Limits      `json:"limits"`
}

// OIDCConfig is what a CI token must say: the issuer whose keys sign it, its
// audience, and the claims pinned to the inventory's delivery workflow. The
// rest of the pins are fixed (see pinToken). An empty Environment is a pin
// too: the token must have no environment claim.
type OIDCConfig struct {
	Issuer            string `json:"issuer"`
	Audience          string `json:"audience"`
	RepositoryID      string `json:"repository_id"`
	RepositoryOwnerID string `json:"repository_owner_id"`
	WorkflowRef       string `json:"workflow_ref"`
	Ref               string `json:"ref"`
	Environment       string `json:"environment"`
}

// Limits bound what one identity, or anyone, can make the store do.
type Limits struct {
	MaxBodyBytes        int64 `json:"max_body_bytes"`
	MinFreeBytes        int64 `json:"min_free_bytes"`
	CIMaxVersions       int   `json:"ci_max_versions"`
	CIMaxBytes          int64 `json:"ci_max_bytes"`
	PerMinute           int   `json:"per_minute"`
	UnverifiedPerMinute int   `json:"unverified_per_minute"`
}

// GitHubIssuer is the issuer of GitHub Actions' OIDC tokens.
const GitHubIssuer = "https://token.actions.githubusercontent.com"

var (
	digitsPattern      = regexp.MustCompile(`^[0-9]{1,20}$`)
	refPattern         = regexp.MustCompile(`^refs/heads/[A-Za-z0-9._/-]{1,200}$`)
	workflowRefPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/\.github/workflows/[A-Za-z0-9_.-]+\.ya?ml@refs/heads/[A-Za-z0-9._/-]+$`)
	environmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,255}$`)
)

// LoadConfig reads and checks the configuration file.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseConfig(data)
}

// ParseConfig reads a configuration, fills in the defaults, and checks it.
func ParseConfig(data []byte) (*Config, error) {
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("configuration: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("configuration: more than one JSON value")
	}
	cfg.defaults()
	if err := cfg.check(); err != nil {
		return nil, fmt.Errorf("configuration: %w", err)
	}
	return &cfg, nil
}

func (c *Config) defaults() {
	if c.SSHKeygen == "" {
		c.SSHKeygen = "ssh-keygen"
	}
	if c.PruneKeep == 0 {
		c.PruneKeep = 20
	}
	l := &c.Limits
	setDefault(&l.MaxBodyBytes, 32<<20)
	setDefault(&l.MinFreeBytes, 2<<30)
	setDefault(&l.CIMaxVersions, 50)
	setDefault(&l.CIMaxBytes, 1<<30)
	setDefault(&l.PerMinute, 60)
	setDefault(&l.UnverifiedPerMinute, 10)
	if o := c.OIDC; o != nil {
		if o.Issuer == "" {
			o.Issuer = GitHubIssuer
		}
		if o.Audience == "" {
			o.Audience = "fleet-store:" + c.Hostname
		}
		if o.Ref == "" {
			o.Ref = "refs/heads/main"
		}
	}
}

func setDefault[T int | int64](v *T, d T) {
	if *v == 0 {
		*v = d
	}
}

func (c *Config) check() error {
	if !hostnamePattern.MatchString(c.Hostname) {
		return fmt.Errorf("hostname %q is not a lowercase host name", c.Hostname)
	}
	for name, p := range map[string]string{"data_dir": c.DataDir, "signers_file": c.SignersFile} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("%s must be a clean absolute path, not %q", name, p)
		}
	}
	for _, p := range c.CIPrincipals {
		if !principalPattern.MatchString(p) {
			return fmt.Errorf("ci principal %q", p)
		}
	}
	if c.PruneKeep < 1 {
		return errors.New("prune_keep must be at least 1")
	}
	l := c.Limits
	if l.MaxBodyBytes < 1 || l.MinFreeBytes < 0 || l.CIMaxVersions < 1 || l.CIMaxBytes < 1 || l.PerMinute < 1 || l.UnverifiedPerMinute < 1 {
		return errors.New("every limit must be positive")
	}
	if c.Listen != "" && strings.HasPrefix(c.Listen, "unix:") && !filepath.IsAbs(strings.TrimPrefix(c.Listen, "unix:")) {
		return fmt.Errorf("listen %q: a Unix socket needs an absolute path", c.Listen)
	}
	if o := c.OIDC; o != nil {
		u, err := url.Parse(o.Issuer)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || strings.HasSuffix(o.Issuer, "/") {
			return fmt.Errorf("oidc issuer %q must be an https URL with no trailing slash", o.Issuer)
		}
		if o.Audience == "" || strings.ContainsAny(o.Audience, "\n\r") {
			return errors.New("oidc audience")
		}
		if !digitsPattern.MatchString(o.RepositoryID) || !digitsPattern.MatchString(o.RepositoryOwnerID) {
			return errors.New("oidc repository_id and repository_owner_id must be the inventory's numeric ids")
		}
		if !refPattern.MatchString(o.Ref) {
			return fmt.Errorf("oidc ref %q", o.Ref)
		}
		if !workflowRefPattern.MatchString(o.WorkflowRef) || !strings.HasSuffix(o.WorkflowRef, "@"+o.Ref) {
			return fmt.Errorf("oidc workflow_ref %q must be <owner>/<repository>/.github/workflows/<file>@%s", o.WorkflowRef, o.Ref)
		}
		if o.Environment != "" && !environmentPattern.MatchString(o.Environment) {
			return fmt.Errorf("oidc environment %q", o.Environment)
		}
	}
	return nil
}
