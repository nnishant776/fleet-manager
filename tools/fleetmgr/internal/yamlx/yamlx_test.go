package yamlx

import "testing"

func TestTextReadsAValueAsItIsWritten(t *testing.T) {
	m, err := Root("version: 1\nwhen: 2026-10-18\nquoted: \"01\"\nnothing: ~\nlist: [a, b]\nbase: &b age1abc\nalias: *b\n")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"version": "1", "when": "2026-10-18", "quoted": "01", "alias": "age1abc"} {
		if got, present, err := Text(Get(m, key), key); err != nil || !present || got != want {
			t.Errorf("%s: got %q, %v, %v; want %q", key, got, present, err, want)
		}
	}
	for _, key := range []string{"nothing", "absent"} {
		if got, present, err := Text(Get(m, key), key); err != nil || present || got != "" {
			t.Errorf("%s: got %q, %v, %v; want it absent", key, got, present, err)
		}
	}
	if _, _, err := Text(Get(m, "list"), "list"); err == nil || err.Error() != "list is not a single value" {
		t.Errorf("list: %v", err)
	}
}

func TestRootOfDocumentsThatAreNotMappings(t *testing.T) {
	for doc, wantErr := range map[string]bool{"": false, "~\n": false, "just text\n": true, "[1\n": true} {
		m, err := Root(doc)
		if (err != nil) != wantErr || m != nil {
			t.Errorf("%q: got %v, %v", doc, m, err)
		}
	}
}

func TestGetOfWhatIsNotAMapping(t *testing.T) {
	m, err := Root("users: [alice]\n")
	if err != nil {
		t.Fatal(err)
	}
	if Get(Get(m, "users"), "alice") != nil || Get(nil, "x") != nil {
		t.Error("Get found a key in what is not a mapping")
	}
}
