package flows

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// classicKeysScript prints the host's own recipient, from its enrollment
// file, as "own <recipient>", its bundle recipient as "bundle <recipient>" when
// it has one, then "<file> <recipient>" for every classic
// recipient a file of its secrets snapshot is encrypted to. A classic
// recipient is age1 and bech32, which holds no second 1; a post-quantum one
// is age1pq1…. It prints nothing on a host without secrets.
const classicKeysScript = `sudo -n sh -c 'cd /var/lib/fleet/secrets 2>/dev/null || exit 0
sed -n "s/^age_recipient: /own /p" /var/lib/fleet/*.enroll 2>/dev/null | head -n 1
sed -n "s/^bundle_recipient: /bundle /p" /var/lib/fleet/*.enroll 2>/dev/null | head -n 1
for f in hosts/*.yaml users/*/*.yaml; do
  [ -f "$f" ] || continue
  grep -oE "recipient: age1[02-9ac-hj-np-z]+$" "$f" | sed "s|^recipient: |$f |"
done'`

// hostKeysStep is host check's look at the keys the host's files are
// encrypted to. A classic one is noted, not failed: until every key of the
// fleet is post-quantum, a host's files may name one.
var hostKeysStep = engine.Step{
	Title: "Post-quantum keys",
	Why: "A file encrypted to a classic age key could be opened by a quantum computer later, from a copy taken today. " +
		"The files of the host's secrets snapshot are read for the keys they are encrypted to; one that names a classic key is reported, and so is a classic bundle key in the host's enrollment file.",
	Do: engine.Func(reportClassicKeys),
}

func reportClassicKeys(x *engine.Ctx) error {
	res, err := fleetmgr.OnHost(classicKeysScript).RunQuiet(x)
	if err != nil {
		return err
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		x.UI.OK("no secrets on this host")
		return nil
	}
	recovery, _ := secrets.ReadRecoveryRecipient()
	previous, _ := secrets.ReadPreviousRecoveryRecipient()
	own, bundle := "", ""
	files := map[string][]string{} // classic recipient -> the files that name it
	for _, line := range strings.Split(out, "\n") {
		a, b, ok := strings.Cut(strings.TrimSpace(line), " ")
		switch {
		case !ok:
		case a == "own":
			own = b
		case a == "bundle":
			bundle = b
		default:
			files[b] = append(files[b], a)
		}
	}
	if bundle != "" && !agekey.PostQuantum(bundle) {
		x.UI.Note("the host's bundle key is classic (" + agekey.Short(bundle) + "); fleetmgr-secrets-sync init makes post-quantum ones, so look at the host")
	}
	if len(files) == 0 {
		x.UI.OK("every file is encrypted to post-quantum keys only")
		return nil
	}
	keys := make([]string, 0, len(files))
	for r := range files {
		keys = append(keys, r)
	}
	slices.Sort(keys)
	for _, r := range keys {
		names := files[r]
		slices.Sort(names)
		what := "a classic key, " + agekey.Short(r) + ","
		hint := ""
		switch r {
		case own:
			what = "the host's own key, which is classic (" + agekey.Short(r) + "),"
			hint = ": fleetmgr host rekey " + x.Value("host") + " moves the host to a post-quantum one"
		case recovery:
			what = "your recovery key, which is classic (" + agekey.Short(r) + "),"
			hint = ": fleetmgr secrets recovery rotate moves it to a post-quantum one"
		case previous:
			what = "your previous recovery key, which is classic (" + agekey.Short(r) + "),"
			hint = ": a move to a new recovery key is in progress, and fleetmgr secrets recovery finish removes it from every file"
		}
		x.UI.Note(what + " is named by " + plural(len(names), "file") + ": " + strings.Join(names, ", ") + hint)
	}
	return nil
}

// plural is n and the noun, made plural unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
