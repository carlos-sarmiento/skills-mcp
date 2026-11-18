package secret

import "testing"

const key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="

func TestRoundTripAndBinding(t *testing.T) {
	b, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Seal("ghp_secret", "src-a")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(s, "src-a"); err != nil || got != "ghp_secret" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if _, err := b.Open(s, "src-b"); err == nil {
		t.Fatal("token opened for another source")
	}
	if s2, _ := b.Seal("ghp_secret", "src-a"); string(s2) == string(s) {
		t.Fatal("nonce reused")
	}
	if e, _ := b.Seal("", "src-a"); e != nil {
		t.Fatal("empty token sealed to bytes")
	}
	if _, err := New("c2hvcnQ="); err == nil {
		t.Fatal("short key accepted")
	}
}
