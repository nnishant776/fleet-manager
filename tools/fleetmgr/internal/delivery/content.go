package delivery

// What a bundle is called: its refs and its content id.

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"regexp"
	"sort"
)

const (
	ConfigRef  = "refs/config/host"
	SecretsRef = "refs/secrets/host"
	UsersRef   = "refs/users/"
	TagsRef    = "refs/tags/"
)

// BundleRefs are the refs a host's bundle holds, each with its object: the
// host's two branches, each listed user's branch as delivered (its floor or
// later), and the tag object of the manifest.
func BundleRefs(host, config, secrets, tag string, users []Floor) map[string]string {
	refs := map[string]string{
		ConfigRef:                  config,
		SecretsRef:                 secrets,
		TagsRef + TagPrefix + host: tag,
	}
	for _, u := range users {
		refs[UsersRef+u.User] = u.Commit
	}
	return refs
}

// ContentID names what a bundle holds, whatever its ciphertext: the
// lowercase hex SHA-256 of the lines "<refname> <object id>\n" of its refs,
// sorted bytewise, followed by "recipient <age1…>\n", the host's bundle
// recipient. The same commits encrypted again have the same id; a new
// bundle key makes a new one.
func ContentID(refs map[string]string, recipient string) string {
	lines := make([]string, 0, len(refs))
	for ref, obj := range refs {
		lines = append(lines, ref+" "+obj+"\n")
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		io.WriteString(h, l)
	}
	io.WriteString(h, "recipient "+recipient+"\n")
	return hex.EncodeToString(h.Sum(nil))
}

// SHA256 is the lowercase hex SHA-256 of data.
func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The form of a SHA-256 in lowercase hex.
var hash64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Version is what the registry says of an id's newest version.
type Version struct {
	Seq  int
	ETag string
	Size int64
}
