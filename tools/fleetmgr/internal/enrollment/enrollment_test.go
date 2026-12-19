package enrollment

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for name, c := range map[string]struct {
		doc  string
		want File
	}{
		"a host's": {
			"version: 1\nhost: pi\ncreated: 2026-10-18T00:00:00Z\nage_recipient: age1abc\n" +
				"secrets_deploy_pubkey: ssh-ed25519 AAAA fleet-secrets@pi\nconfig_deploy_pubkey: ssh-ed25519 BBBB fleet-config@pi\n",
			File{Version: "1", Host: "pi", AgeRecipient: "age1abc", DeployKey: "ssh-ed25519 AAAA fleet-secrets@pi", ConfigKey: "ssh-ed25519 BBBB fleet-config@pi"},
		},
		"a host's with a bundle key": {
			"version: 1\nhost: pi\nage_recipient: age1pq1abc\nbundle_recipient: age1pq1def\nsecrets_deploy_pubkey: ssh-ed25519 AAAA fleet-secrets@pi\n",
			File{Version: "1", Host: "pi", AgeRecipient: "age1pq1abc", BundleRecipient: "age1pq1def", DeployKey: "ssh-ed25519 AAAA fleet-secrets@pi"},
		},
		"a host's from before the keys were renamed": {
			"version: 1\nhost: pi\nage_recipient: age1abc\ndeploy_pubkey: ssh-ed25519 AAAA fleet-deploy@pi\n",
			File{Version: "1", Host: "pi", AgeRecipient: "age1abc", DeployKey: "ssh-ed25519 AAAA fleet-deploy@pi"},
		},
		"the new key wins over the old": {
			"version: 1\nhost: pi\nsecrets_deploy_pubkey: ssh-ed25519 NEW\ndeploy_pubkey: ssh-ed25519 OLD\n",
			File{Version: "1", Host: "pi", DeployKey: "ssh-ed25519 NEW"},
		},
		"a null new key falls back to the old": {
			"version: 1\nsecrets_deploy_pubkey: ~\ndeploy_pubkey: ssh-ed25519 OLD\n",
			File{Version: "1", DeployKey: "ssh-ed25519 OLD"},
		},
		"a user's": {
			"version: 1\nuser: dave\nage_recipient: age1dave\nsigning_key: ssh-ed25519 CCCC dave fleet signing\n",
			File{Version: "1", User: "dave", AgeRecipient: "age1dave", SigningKey: "ssh-ed25519 CCCC dave fleet signing"},
		},
		"a quoted version": {`version: "1"`, File{Version: "1"}},
		"a null field":     {"version: 1\nconfig_deploy_pubkey: null\n", File{Version: "1"}},
		"an empty file":    {"", File{}},
	} {
		got, err := Parse(c.doc)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
	for name, doc := range map[string]string{
		"not YAML":           "version: [1\n",
		"not a mapping":      "just some text\n",
		"a list for a value": "version: 1\nage_recipient: [age1a, age1b]\n",
	} {
		if e, err := Parse(doc); err == nil {
			t.Errorf("%s: read as %+v", name, e)
		}
	}
}

func TestParseOfAHostWithoutDeployKeys(t *testing.T) {
	e, err := Parse("version: 1\nhost: pi\nage_recipient: age1abc\nbundle_recipient: age1pq1def\n")
	if err != nil {
		t.Fatal(err)
	}
	if e.DeployKey != "" || e.ConfigKey != "" {
		t.Errorf("deploy keys %q and %q from a file with none", e.DeployKey, e.ConfigKey)
	}
}

func TestTheChecksSayWhatIsWrong(t *testing.T) {
	good := File{Version: "1", Host: "pi", AgeRecipient: "age1abc", DeployKey: "ssh-ed25519 AAAA", ConfigKey: "ssh-ed25519 BBBB"}
	for name, c := range map[string]struct {
		check func(File) error
		file  File
		want  string
	}{
		"version":        {File.CheckVersion, File{Version: "2"}, "unsupported enrollment file version '2'"},
		"no version":     {File.CheckVersion, File{}, "unsupported enrollment file version ''"},
		"recipient":      {File.CheckRecipient, File{AgeRecipient: "age1ABC"}, "malformed age_recipient in the enrollment file"},
		"no recipient":   {File.CheckRecipient, File{}, "malformed age_recipient in the enrollment file"},
		"deploy key":     {File.CheckKeys, File{DeployKey: "ssh-rsa AAAA"}, "secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key"},
		"config key":     {File.CheckKeys, File{DeployKey: "ssh-ed25519 AAAA", ConfigKey: "ssh-rsa BBBB"}, "config_deploy_pubkey in the enrollment file is not an ssh-ed25519 key"},
		"good version":   {File.CheckVersion, good, ""},
		"good recipient": {File.CheckRecipient, good, ""},
		"good keys":      {File.CheckKeys, good, ""},
		"no keys":        {File.CheckKeys, File{}, ""},
	} {
		err := c.check(c.file)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || err.Error() != c.want):
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

func TestCheckBundleRecipient(t *testing.T) {
	const age = "age1pq1hostage"
	for name, c := range map[string]struct{ bundle, want string }{
		"absent is allowed":      {"", ""},
		"post-quantum":           {"age1pq1hostbundle", ""},
		"classic is refused":     {"age1vqk5ztslmuzddvyphz46t4v6cnfaedtx6hr36xjcva59fjguas4s7qkzrd", "classic bundle key"},
		"the age key is refused": {age, "same as age_recipient"},
		"malformed is refused":   {"age1pq1UPPER", "malformed bundle_recipient"},
		"not an age key":         {"ssh-ed25519 AAAA", "malformed bundle_recipient"},
	} {
		err := File{AgeRecipient: age, BundleRecipient: c.bundle}.CheckBundleRecipient()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want it to say %q", name, err, c.want)
		}
	}
}
