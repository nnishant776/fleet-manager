package delivery

import (
	"bytes"
	"strings"
	"testing"
)

// Padmé's sizes, worked out by hand: E = floor(log2 L), S = floor(log2 E)+1,
// L rounded up to a multiple of 2^(E-S).
func TestPadmeSizes(t *testing.T) {
	for _, c := range []struct{ n, want int64 }{
		{0, 0}, {1, 1}, {2, 2}, {5, 5}, {9, 10}, {100, 104},
		{65536, 65536}, {65537, 67584}, {100000, 100352}, {1000000, 1015808},
		{1 << 25, 1 << 25}, {1<<25 + 1, 1<<25 + 1<<20},
	} {
		if got := Padme(c.n); got != c.want {
			t.Errorf("Padme(%d) = %d, want %d", c.n, got, c.want)
		}
	}
}

// Padmé is never under the length, and at most 12% over it.
func TestPadmeOverheadIsAtMost12Percent(t *testing.T) {
	check := func(n int64) {
		p := Padme(n)
		if p < n || float64(p-n) > 0.12*float64(n) {
			t.Fatalf("Padme(%d) = %d", n, p)
		}
	}
	for n := int64(1); n < 1<<20; n++ {
		check(n)
	}
	for n := int64(1 << 20); n < 1<<40; n = n*3/2 + 7 {
		check(n)
		check(n + 1)
	}
}

// The padded size counts the line, and is at least 64 KiB.
func TestPaddedSize(t *testing.T) {
	for _, c := range []struct{ n, want int64 }{
		{0, 65536}, {1000, 65536}, {65509, 65536}, {65510, 67584}, {100000, 100352},
	} {
		if got := PaddedSize(c.n); got != c.want {
			t.Errorf("PaddedSize(%d) = %d, want %d", c.n, got, c.want)
		}
	}
	if PadLine(65509) != "fleetmgr-delivery-v1 65509\n" || len(PadLine(65509))+65509 != 65536 {
		t.Errorf("the line %q", PadLine(65509))
	}
}

// The plaintext is the line, the bundle and zeros, or without pad no zeros;
// Unpad gives the bundle back.
func TestWritePlaintextAndUnpad(t *testing.T) {
	bundle := []byte("# v2 git bundle\nsome objects\x00\x01")
	for _, pad := range []bool{true, false} {
		var b bytes.Buffer
		n, err := WritePlaintext(&b, bytes.NewReader(bundle), int64(len(bundle)), pad)
		if err != nil || n != int64(b.Len()) {
			t.Fatalf("pad %v: %d %v", pad, n, err)
		}
		want := int64(len(PadLine(int64(len(bundle))))) + int64(len(bundle))
		if pad {
			want = PadFloor
		}
		if n != want || !strings.HasPrefix(b.String(), "fleetmgr-delivery-v1 30\n# v2 git bundle") {
			t.Errorf("pad %v: %d bytes, want %d: %q", pad, n, want, b.String()[:40])
		}
		got, err := Unpad(b.Bytes())
		if err != nil || !bytes.Equal(got, bundle) {
			t.Errorf("pad %v: unpadded %q, %v", pad, got, err)
		}
	}
	if _, err := WritePlaintext(&bytes.Buffer{}, bytes.NewReader(bundle), int64(len(bundle))+1, true); err == nil {
		t.Error("wrote a bundle shorter than its length")
	}
}

func TestUnpadRefusesAnythingElse(t *testing.T) {
	zeros := string(make([]byte, 10))
	for name, plain := range map[string]string{
		"no line":            "# v2 git bundle\n",
		"another magic":      "fleetmgr-delivery-v2 3\nabc",
		"a leading zero":     "fleetmgr-delivery-v1 03\nabc",
		"a sign":             "fleetmgr-delivery-v1 +3\nabc",
		"two spaces":         "fleetmgr-delivery-v1  3\nabc",
		"CRLF":               "fleetmgr-delivery-v1 3\r\nabc",
		"thirteen digits":    "fleetmgr-delivery-v1 1000000000000\nabc",
		"too short":          "fleetmgr-delivery-v1 4\nabc",
		"not zeros after":    "fleetmgr-delivery-v1 3\nabc" + zeros + "x",
		"a newline after":    "fleetmgr-delivery-v1 3\nabc\n",
		"no newline at all":  "fleetmgr-delivery-v1 3",
		"a byte before":      " fleetmgr-delivery-v1 3\nabc",
		"a space at the end": "fleetmgr-delivery-v1 3 \nabc",
	} {
		if b, err := Unpad([]byte(plain)); err == nil {
			t.Errorf("%s: took %q", name, b)
		}
	}
	if b, err := Unpad([]byte("fleetmgr-delivery-v1 0\n" + zeros)); err != nil || len(b) != 0 {
		t.Errorf("an empty bundle: %q %v", b, err)
	}
}
