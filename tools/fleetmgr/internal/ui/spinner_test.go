package ui

import (
	"bytes"
	"strings"
	"testing"
)

// A spinner on a terminal may be stopped twice: host reboot stops it when
// the host is back, and again on its way out. That used to panic, closing a
// closed channel; tests did not see it, since off a terminal Spinner returns
// a stop that does nothing.
func TestSpinnerStopsTwice(t *testing.T) {
	var out bytes.Buffer
	u := NewScripted(&out, strings.NewReader(""))
	stop := u.Spinner("waiting for pi1 to come back")
	stop()
	stop()
}
