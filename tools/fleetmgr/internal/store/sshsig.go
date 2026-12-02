package store

// The maintainer's identity: a request signed with ssh-keygen -Y sign -n
// fleet-store, checked with ssh-keygen -Y verify against the store's own
// signers file. The signature goes to ssh-keygen through a file and the
// signed string on its standard input; no shell is involved.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	armourBegin = "-----BEGIN SSH SIGNATURE-----"
	armourEnd   = "-----END SSH SIGNATURE-----"
	// The largest X-Fleet-Signature taken: an RSA 8192 signature is about
	// 1.5 KiB of base64, a security key's a little more than an Ed25519's.
	maxSignatureHeader = 8 << 10
)

// decodeSignature reads X-Fleet-Signature: the base64 between the sshsig
// armour's first and last lines, joined into one line, and nothing else: no
// armour lines, no whitespace, canonical base64. The result is the binary
// signature, which starts with SSHSIG; armour makes the file ssh-keygen
// reads from it again.
func decodeSignature(header string) ([]byte, error) {
	if header == "" || len(header) > maxSignatureHeader || !signatureLine.MatchString(header) {
		return nil, errors.New("signature is not one line of base64")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(header)
	if err != nil {
		return nil, errors.New("signature is not base64")
	}
	if !bytes.HasPrefix(raw, []byte("SSHSIG")) {
		return nil, errors.New("not an ssh signature")
	}
	return raw, nil
}

// signatureLine is base64, padded, on one line.
var signatureLine = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)

// armour is the signature as ssh-keygen writes it: 70 characters a line.
func armour(sig []byte) []byte {
	b64 := base64.StdEncoding.EncodeToString(sig)
	var out bytes.Buffer
	out.WriteString(armourBegin + "\n")
	for len(b64) > 70 {
		out.WriteString(b64[:70] + "\n")
		b64 = b64[70:]
	}
	out.WriteString(b64 + "\n" + armourEnd + "\n")
	return out.Bytes()
}

// sigVerifier checks a signature over a message for a principal, and gives
// the fingerprint of the key that made it.
type sigVerifier interface {
	Verify(ctx context.Context, principal string, sig, message []byte) (fingerprint string, err error)
}

// sshKeygen verifies with ssh-keygen -Y verify -n fleet-store.
type sshKeygen struct {
	program string // ssh-keygen
	signers string // the store's signers file
}

var goodSignature = regexp.MustCompile(`^Good "fleet-store" signature for (\S+) with \S+ key (SHA256:[A-Za-z0-9+/]+=*)\n?$`)

func (s sshKeygen) Verify(ctx context.Context, principal string, sig, message []byte) (string, error) {
	if !principalPattern.MatchString(principal) {
		return "", errors.New("principal")
	}
	dir, err := os.MkdirTemp("", "fleetmgr-store-sig-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	sigFile := filepath.Join(dir, "request.sig")
	if err := os.WriteFile(sigFile, armour(sig), 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.program, "-Y", "verify", "-n", Namespace,
		"-f", s.signers, "-I", principal, "-s", sigFile)
	cmd.Stdin = bytes.NewReader(message)
	cmd.Env = []string{}
	var out, errOut limitedBuffer
	out.max, errOut.max = 4096, 4096
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		// Some refusals are on standard output (a principal the key is not
		// listed for), most on standard error.
		reason := firstLine(errOut.String())
		if reason == "" {
			reason = firstLine(out.String())
		}
		return "", fmt.Errorf("ssh-keygen: %s", reason)
	}
	m := goodSignature.FindStringSubmatch(out.String())
	if m == nil || m[1] != principal {
		return "", errors.New("ssh-keygen: unexpected answer")
	}
	return m[2], nil
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// firstLine is the first line of s that is not blank.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
