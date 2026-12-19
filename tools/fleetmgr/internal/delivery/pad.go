package delivery

// The padding of every delivery, whatever carries it (The encrypted file,
// in docs/delivery-internals.md): the plaintext age encrypts is a line
// naming the bundle's length, the bundle, then zero bytes up to a size that
// says little beyond the bundle's order of magnitude. age refuses bytes after its last chunk,
// so the padding goes inside the encryption. A host takes exactly that many
// bytes after the line as the bundle, and refuses the file unless the rest
// is zeros.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"regexp"
	"strconv"
)

// PadMagic begins a delivery's plaintext.
const PadMagic = "fleetmgr-delivery-v1"

// PadFloor is the least a padded plaintext takes: 64 KiB.
const PadFloor = 64 << 10

// MaxBundleLen is the largest bundle the line can name: twelve digits.
const MaxBundleLen = 999_999_999_999

// padLineRe is the first line, without its LF, as hosts read it.
var padLineRe = regexp.MustCompile(`^fleetmgr-delivery-v1 (0|[1-9][0-9]{0,11})$`)

// PadLine is the first line of the plaintext of a bundle of n bytes,
// "fleetmgr-delivery-v1 <n>\n".
func PadLine(n int64) string { return PadMagic + " " + strconv.FormatInt(n, 10) + "\n" }

// Padme is the size Padmé pads n bytes to: with E the floor of log2 n and S
// the floor of log2 E plus one, n rounded up to a multiple of 2^(E-S). It is
// at most 12% over n, and a padded size tells only about log log n bits.
func Padme(n int64) int64 {
	if n < 2 {
		return n
	}
	e := bits.Len64(uint64(n)) - 1 // floor(log2 n)
	s := bits.Len64(uint64(e))     // floor(log2 e) + 1
	mask := int64(1)<<(e-s) - 1
	return (n + mask) &^ mask
}

// PaddedSize is the size of the padded plaintext of a bundle of n bytes:
// Padmé of the line and the bundle, at least PadFloor.
func PaddedSize(n int64) int64 {
	return max(PadFloor, Padme(int64(len(PadLine(n)))+n))
}

// WritePlaintext writes the plaintext of the bundle of n bytes read from
// bundle: the line, the bundle, and with pad the zeros up to PaddedSize(n).
// It returns how many bytes it wrote.
func WritePlaintext(w io.Writer, bundle io.Reader, n int64, pad bool) (int64, error) {
	if n < 0 || n > MaxBundleLen {
		return 0, fmt.Errorf("a bundle of %d bytes is more than a delivery can name", n)
	}
	written, err := io.WriteString(w, PadLine(n))
	total := int64(written)
	if err != nil {
		return total, err
	}
	copied, err := io.Copy(w, io.LimitReader(bundle, n))
	total += copied
	if err != nil {
		return total, err
	}
	if copied != n {
		return total, fmt.Errorf("the bundle ended after %d of its %d bytes", copied, n)
	}
	if !pad {
		return total, nil
	}
	zeros := make([]byte, 32<<10)
	for rest := PaddedSize(n) - total; rest > 0; {
		k, err := w.Write(zeros[:min(rest, int64(len(zeros)))])
		total += int64(k)
		rest -= int64(k)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// Unpad checks a delivery's plaintext as hosts do and returns the bundle in
// it: the line, exactly the bytes it names, then nothing but zeros.
func Unpad(plain []byte) ([]byte, error) {
	line, rest, ok := bytes.Cut(plain, []byte("\n"))
	if !ok || !padLineRe.Match(line) {
		return nil, errors.New("the plaintext does not begin with a line fleetmgr-delivery-v1 <length>")
	}
	n, _ := strconv.ParseInt(string(line[len(PadMagic)+1:]), 10, 64)
	if int64(len(rest)) < n {
		return nil, fmt.Errorf("the line names %d bytes, and %d follow it", n, len(rest))
	}
	if !allZero(rest[n:]) {
		return nil, errors.New("the bundle is followed by something other than zeros")
	}
	return rest[:n], nil
}

// allZero says whether every byte of b is zero.
func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
