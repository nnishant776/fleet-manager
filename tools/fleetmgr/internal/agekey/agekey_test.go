package agekey

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for r, want := range map[string]bool{
		"age1vqk5ztslmuzddvyphz46t4v6cnfaedtx6hr36xjcva59fjguas4s7qkzrd": true,
		"age1pq1ux5g5fgffqrgc8cat9jv5e2x5e9h2":                           true,
		"age1":                                                           false,
		"age1pq1UPPER":                                                   false,
		"ssh-ed25519 AAAA":                                               false,
		" age1abc":                                                       false,
	} {
		if Valid(r) != want {
			t.Errorf("Valid(%q) = %v", r, !want)
		}
	}
}

func TestShortKeepsAClassicOneWholeAndCutsAPostQuantumOne(t *testing.T) {
	classic := "age1vqk5ztslmuzddvyphz46t4v6cnfaedtx6hr36xjcva59fjguas4s7qkzrd"
	if got := Short(classic); got != classic {
		t.Errorf("Short(classic) = %q", got)
	}
	pq := "age1pq1" + strings.Repeat("q", 1952)
	got := Short(pq)
	if !strings.HasPrefix(pq, strings.TrimSuffix(got, "…")) || !strings.HasSuffix(got, "…") || len(got) > 30 {
		t.Errorf("Short(pq) = %q", got)
	}
}

func TestPostQuantum(t *testing.T) {
	for r, want := range map[string]bool{
		"age1pq1ux5g5fgffqrgc8cat9jv5e2x5e9h2": true,
		"age1vqk5ztslmuzddvyphz46t4v6cnfaedtx": false,
		"age1pqrstuvw":                         false,
	} {
		if PostQuantum(r) != want {
			t.Errorf("PostQuantum(%q) = %v", r, !want)
		}
	}
}
