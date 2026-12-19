// Package enrollment reads enrollment files, the public identity a host or a
// user gives to be enrolled, and checks what their fields hold.
package enrollment

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/yamlx"
)

// Version is the version of the enrollment files the tool reads.
const Version = "1"

// File is what an enrollment file says: a host's, which
// fleetmgr-secrets-sync init writes, or a user's, which fleetmgr user init
// writes. A field the file does not have is empty.
type File struct {
	Version, Host, User, AgeRecipient string
	// BundleRecipient is bundle_recipient, the public half of the host's
	// bundle key, which delivery bundles are sealed to; files written before
	// hosts had one lack it.
	BundleRecipient string
	// DeployKey is secrets_deploy_pubkey, or deploy_pubkey in a file
	// written before the keys were renamed.
	DeployKey string
	// ConfigKey is config_deploy_pubkey, which files written before hosts
	// had a configuration key lack.
	ConfigKey  string
	SigningKey string
}

// Parse reads an enrollment file. It checks only that the file is one;
// whether its fields hold what they should is for the checks below, and for
// the caller.
func Parse(doc string) (File, error) {
	m, err := yamlx.Root(doc)
	if err != nil {
		return File{}, fmt.Errorf("the enrollment file: %w", err)
	}
	var e File
	for _, f := range []struct {
		key string
		to  *string
	}{
		{"version", &e.Version}, {"host", &e.Host}, {"user", &e.User}, {"age_recipient", &e.AgeRecipient},
		{"bundle_recipient", &e.BundleRecipient},
		{"config_deploy_pubkey", &e.ConfigKey}, {"signing_key", &e.SigningKey},
	} {
		if *f.to, _, err = yamlx.Text(yamlx.Get(m, f.key), f.key); err != nil {
			return File{}, fmt.Errorf("the enrollment file: %w", err)
		}
	}
	for _, key := range []string{"secrets_deploy_pubkey", "deploy_pubkey"} {
		v, present, err := yamlx.Text(yamlx.Get(m, key), key)
		if err != nil {
			return File{}, fmt.Errorf("the enrollment file: %w", err)
		}
		if present {
			e.DeployKey = v
			break
		}
	}
	return e, nil
}

// CheckVersion checks that the file is of the version the tool reads.
func (self File) CheckVersion() error {
	if self.Version != Version {
		return fmt.Errorf("unsupported enrollment file version '%s'", self.Version)
	}
	return nil
}

// CheckRecipient checks that age_recipient is an age recipient.
func (self File) CheckRecipient() error {
	if !agekey.Valid(self.AgeRecipient) {
		return errors.New("malformed age_recipient in the enrollment file")
	}
	return nil
}

// CheckKeys checks the deploy keys a host's file names: each is an
// ssh-ed25519 key. Either may be absent: both are from the file of a host
// that takes deliveries, and the configuration key from files written before
// hosts had one.
func (self File) CheckKeys() error {
	if self.DeployKey != "" && !strings.HasPrefix(self.DeployKey, "ssh-ed25519 ") {
		return errors.New("secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key")
	}
	if self.ConfigKey != "" && !strings.HasPrefix(self.ConfigKey, "ssh-ed25519 ") {
		return errors.New("config_deploy_pubkey in the enrollment file is not an ssh-ed25519 key")
	}
	return nil
}

// CheckBundleRecipient checks bundle_recipient against age_recipient: when
// there is one, it is an age recipient, a post-quantum one, and not the
// host's own. A file without one passes, as files written before hosts had a
// bundle key do.
func (self File) CheckBundleRecipient() error {
	bundle := self.BundleRecipient
	if bundle == "" {
		return nil
	}
	if !agekey.Valid(bundle) {
		return errors.New("malformed bundle_recipient in the enrollment file")
	}
	if !agekey.PostQuantum(bundle) {
		return fmt.Errorf("the enrollment file names a classic bundle key, %s; a bundle key is post-quantum, age1pq1…", agekey.Short(bundle))
	}
	if bundle == self.AgeRecipient {
		return errors.New("bundle_recipient in the enrollment file is the same as age_recipient; the bundle key is a key of its own")
	}
	return nil
}
