package redact

import "testing"

func TestFingerprint(t *testing.T) {
	a, b := Fingerprint("session-1"), Fingerprint("session-2")
	if len(a) != 12 || a == b || a != Fingerprint("session-1") {
		t.Errorf("got %q and %q", a, b)
	}
	if Fingerprint("") != "" {
		t.Error("an empty id has no fingerprint")
	}
}
