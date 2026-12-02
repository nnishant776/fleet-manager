package store

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHKeygenVerify(t *testing.T) {
	key := newSSHKey(t, "maint")
	other := newSSHKey(t, "other")
	dir := t.TempDir()
	signers := writeFile(t, filepath.Join(dir, "store_signers"), "maint@example.org namespaces=\"fleet-store\" "+key.pub+"\n")
	gitSigners := writeFile(t, filepath.Join(dir, "allowed_signers"), "maint@example.org namespaces=\"git\" "+key.pub+"\n")
	v := sshKeygen{program: "ssh-keygen", signers: signers}
	msg := []byte("fleet-store-v1\nPOST\nstore.example.org\n/v1/retire/" + id1 + "\n-\n-\n-\n2026-12-02T10:00:00Z\n" + n32 + "\n")
	ctx := context.Background()

	sig, err := decodeSignature(key.signRaw(t, Namespace, msg))
	if err != nil {
		t.Fatal(err)
	}
	fp, err := v.Verify(ctx, "maint@example.org", sig, msg)
	if err != nil {
		t.Fatalf("a good signature: %v", err)
	}
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("fingerprint %q", fp)
	}

	if _, err := v.Verify(ctx, "other@example.org", sig, msg); err == nil || !strings.Contains(err.Error(), "Could not verify") {
		t.Errorf("another principal: %v", err)
	}
	if _, err := v.Verify(ctx, "maint@example.org", sig, append([]byte{}, append(msg[:len(msg)-1], 'x', '\n')...)); err == nil {
		t.Error("another message: accepted")
	}
	if _, err := v.Verify(ctx, "-maint", sig, msg); err == nil {
		t.Error("a principal that looks like an option: accepted")
	}
	// The same key in namespace git, as commits are signed, does not
	// verify as a store request, and the inventory's own file, which binds
	// the key to git, refuses a store request.
	gitSig, err := decodeSignature(key.signRaw(t, "git", msg))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, "maint@example.org", gitSig, msg); err == nil {
		t.Error("a signature in namespace git: accepted")
	}
	if _, err := (sshKeygen{program: "ssh-keygen", signers: gitSigners}).Verify(ctx, "maint@example.org", sig, msg); err == nil {
		t.Error("the git-only signers file: accepted")
	}
	otherSig, _ := decodeSignature(other.signRaw(t, Namespace, msg))
	if _, err := v.Verify(ctx, "maint@example.org", otherSig, msg); err == nil {
		t.Error("a key not in the signers file: accepted")
	}
}

func TestDecodeSignature(t *testing.T) {
	key := newSSHKey(t, "maint")
	joined := key.signRaw(t, Namespace, []byte("m\n"))
	blob, err := decodeSignature(joined)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(armour(blob)); got != key.armoured(t, Namespace, []byte("m\n"), blob) {
		t.Fatalf("armour differs from ssh-keygen's:\n%s", got)
	}
	// "SSHSIGx" with padding bits that are not zero: not canonical.
	loose := base64.StdEncoding.EncodeToString([]byte("SSHSIGx"))
	loose = loose[:len(loose)-3] + "B=="
	for name, v := range map[string]string{
		"empty":            "",
		"not base64":       "not base64!",
		"not sshsig":       base64.StdEncoding.EncodeToString([]byte("hello")),
		"too long":         strings.Repeat("A", maxSignatureHeader+4),
		"whole armour":     base64.StdEncoding.EncodeToString(armour(blob)),
		"armour lines":     armourBegin + joined + armourEnd,
		"a newline inside": joined[:40] + "\n" + joined[40:],
		"a space inside":   joined[:40] + " " + joined[40:],
		"trailing newline": joined + "\n",
		"no padding":       strings.TrimRight(joined, "="),
		"loose padding":    loose,
	} {
		if v == joined {
			continue
		}
		if _, err := decodeSignature(v); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
