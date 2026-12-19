package secrets

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/yamlx"
)

// The files the tool reads itself, rather than with yq: enrollment files,
// and the clear parts of sops files, which are their keys, their nesting and
// the recipients in their metadata (sops encrypts the values only). They are
// read with yamlx, as they are written.

// Enrollment is what an enrollment file says: a host's, which
// fleetmgr-secrets-sync init writes, or a user's, which fleetmgr user init
// writes. A field the file does not have is empty.
type Enrollment struct {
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

// ParseEnrollment reads an enrollment file. It checks only that the file is
// one; whether its fields hold what they should is for the caller to check.
func ParseEnrollment(doc string) (Enrollment, error) {
	m, err := yamlx.Root(doc)
	if err != nil {
		return Enrollment{}, fmt.Errorf("the enrollment file: %w", err)
	}
	var e Enrollment
	for _, f := range []struct {
		key string
		to  *string
	}{
		{"version", &e.Version}, {"host", &e.Host}, {"user", &e.User}, {"age_recipient", &e.AgeRecipient},
		{"bundle_recipient", &e.BundleRecipient},
		{"config_deploy_pubkey", &e.ConfigKey}, {"signing_key", &e.SigningKey},
	} {
		if *f.to, _, err = yamlx.Text(yamlx.Get(m, f.key), f.key); err != nil {
			return Enrollment{}, fmt.Errorf("the enrollment file: %w", err)
		}
	}
	for _, key := range []string{"secrets_deploy_pubkey", "deploy_pubkey"} {
		v, present, err := yamlx.Text(yamlx.Get(m, key), key)
		if err != nil {
			return Enrollment{}, fmt.Errorf("the enrollment file: %w", err)
		}
		if present {
			e.DeployKey = v
			break
		}
	}
	return e, nil
}

// RecipientsIn are the age recipients a sops file is encrypted to, from its
// metadata (.sops.age[].recipient), in the order the file lists them.
func RecipientsIn(doc string) ([]string, error) {
	m, err := yamlx.Root(doc)
	if err != nil {
		return nil, err
	}
	age := yamlx.Get(yamlx.Get(m, "sops"), "age")
	if yamlx.IsNull(age) {
		return nil, nil
	}
	if age.Kind != yaml.SequenceNode {
		return nil, errors.New("sops.age is not a list")
	}
	var out []string
	for _, item := range age.Content {
		r, present, err := yamlx.Text(yamlx.Get(yamlx.Deref(item), "recipient"), "a recipient in sops.age")
		if err != nil {
			return nil, err
		}
		if present {
			out = append(out, r)
		}
	}
	return out, nil
}

// ListedUsers are the users a host's file lists under users, in the order
// it lists them.
func ListedUsers(doc string) ([]string, error) {
	m, err := yamlx.Root(doc)
	if err != nil {
		return nil, err
	}
	users := yamlx.Get(m, "users")
	if yamlx.IsNull(users) {
		return nil, nil
	}
	if users.Kind != yaml.MappingNode {
		return nil, errors.New("users is not a mapping of users")
	}
	var out []string
	for i := 0; i+1 < len(users.Content); i += 2 {
		out = append(out, users.Content[i].Value)
	}
	return out, nil
}

// HasKey says whether a file holds a value other than null at a path of
// keys: users, alice for a listed user, or the parts of a nested secret's
// name. A path through something that is not a mapping leads nowhere.
func HasKey(doc string, path ...string) (bool, error) {
	n, err := yamlx.Root(doc)
	if err != nil {
		return false, err
	}
	for _, key := range path {
		n = yamlx.Get(n, key)
	}
	return !yamlx.IsNull(n), nil
}

// Shape is a file as nested maps, for CheckPlace: a mapping is a
// map[string]any, null is nil, and anything else is as it is written. An
// empty file has no shape, nil.
func Shape(doc string) (map[string]any, error) {
	m, err := yamlx.Root(doc)
	if err != nil || m == nil {
		return nil, err
	}
	return shape(m).(map[string]any), nil
}

func shape(n *yaml.Node) any {
	n = yamlx.Deref(n)
	switch {
	case yamlx.IsNull(n):
		return nil
	case n.Kind == yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = shape(n.Content[i+1])
		}
		return out
	case n.Kind == yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, c := range n.Content {
			out[i] = shape(c)
		}
		return out
	}
	return n.Value
}
