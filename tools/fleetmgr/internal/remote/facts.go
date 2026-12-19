package remote

import "strings"

// Facts reads the key=value lines a host reports, such as its boot id and
// revision. Lines and values are trimmed, a line with no = is passed over,
// and a key given more than once keeps each value, newline-joined.
func Facts(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if prev, seen := m[k]; seen {
			v = prev + "\n" + v
		}
		m[k] = strings.TrimSpace(v)
	}
	return m
}

// HostName is the address ssh connects to, from the output of ssh -G
// (ConfigArgs), or "" if it names none.
func HostName(config string) string {
	name := ""
	for _, line := range strings.Split(config, "\n") {
		if v, ok := strings.CutPrefix(line, "hostname "); ok && strings.TrimSpace(v) != "" {
			name = strings.TrimSpace(v)
		}
	}
	return name
}
