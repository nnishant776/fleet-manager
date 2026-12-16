package secrets

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// EnrollSumInput is the hash the installer shows for the enrollment file.
var EnrollSumInput = engine.Input{
	Name:   "enroll-sha256",
	Prompt: "The enrollment file's SHA-256",
	Help:   "The enrollment file's SHA-256, as the installer shows it or sudo fleetmgr-identity --sum prints it on the host; the sha256: in front, spaces and capitals are ignored (quote it when it has spaces), and at least its first 32 hex digits are needed",
}

// minSumDigits is the fewest hex digits of the hash that are compared.
const minSumDigits = 32

// CheckEnrollmentSum says whether doc is the file whose sha256 the installer
// showed: given, with spaces ignored and any case, must be at least the first
// 32 hex digits of the file's sha256.
func CheckEnrollmentSum(doc, given string) error {
	digits := strings.ToLower(strings.Join(strings.Fields(given), ""))
	if digits == "" {
		return errors.New("no sha256 was given for the enrollment file")
	}
	digits = strings.TrimPrefix(digits, "sha256:")
	if strings.IndexFunc(digits, func(c rune) bool { return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') }) >= 0 {
		return errors.New("the sha256 must be hex digits only (0-9, a-f)")
	}
	if len(digits) < minSumDigits {
		return fmt.Errorf("the sha256 needs at least its first %d hex digits, %d were given", minSumDigits, len(digits))
	}
	sum := sha256.Sum256([]byte(doc))
	full := hex.EncodeToString(sum[:])
	if !strings.HasPrefix(full, digits) {
		return fmt.Errorf("this is not the file the host made: its sha256 starts %s, the installer showed %s", full[:16], digits[:min(16, len(digits))])
	}
	return nil
}

// CheckEnrollmentSumStep checks the file ReadEnrollment read against the
// hash the installer showed.
func CheckEnrollmentSumStep() engine.Step {
	return engine.Step{
		Title: "Check the enrollment file against the installer's hash",
		Why:   "The file may come on a USB stick or as a copy over SSH. The SHA-256 the installer shows on its own screen proves it is the file the host made; if they differ, nothing is changed.",
		Do: engine.Func(func(x *engine.Ctx) error {
			if err := CheckEnrollmentSum(x.Value("enrollment"), x.Value("enroll-sha256")); err != nil {
				return err
			}
			x.UI.OK("the sha256 matches")
			return nil
		}),
	}
}
