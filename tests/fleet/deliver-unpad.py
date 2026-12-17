# Takes a delivery's bundle out of its padding, as a host does, and checks
# the padding is what fleetmgr host deliver writes: the line
# "fleetmgr-delivery-v1 <length>", exactly that many bytes, then zeros only,
# up to the Padmé size of the line and the bundle, at least 64 KiB.
#
# python3 deliver-unpad.py PLAINTEXT BUNDLE
import re
import sys

data = open(sys.argv[1], "rb").read()
line, newline, rest = data.partition(b"\n")
m = re.fullmatch(rb"fleetmgr-delivery-v1 (0|[1-9][0-9]{0,11})", line)
if not newline or not m:
    sys.exit("the plaintext does not begin with a line fleetmgr-delivery-v1 <length>")
n = int(m[1])
if len(rest) < n or rest[n:].strip(b"\0"):
    sys.exit("the bundle is not followed by zeros only")


def padme(length):
    if length < 2:
        return length
    e = length.bit_length() - 1
    s = e.bit_length()
    mask = (1 << (e - s)) - 1
    return (length + mask) & ~mask


want = max(64 << 10, padme(len(line) + 1 + n))
if len(data) != want:
    sys.exit("the plaintext is %d bytes, not the %d its padding makes" % (len(data), want))
with open(sys.argv[2], "wb") as f:
    f.write(rest[:n])
