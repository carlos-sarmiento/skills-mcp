package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// scripts/validate-arbitrary-uid.sh starts the built image with a hand-written
// config, and the container job fails when that config stops validating: a
// required key added here breaks that job, and nothing else notices until CI
// says so. This reads the script, extracts the config it writes and validates
// it, so the two cannot drift apart.
func TestSmokeScriptConfigValidates(t *testing.T) {
	raw, err := os.ReadFile("../../scripts/validate-arbitrary-uid.sh")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "config.yaml\" <<EOF\n"
	start := strings.Index(string(raw), marker)
	if start < 0 {
		t.Fatal("could not find the config heredoc in the smoke script")
	}
	rest := string(raw)[start+len(marker):]
	end := strings.Index(rest, "\nEOF\n")
	if end < 0 {
		t.Fatal("could not find the end of the config heredoc")
	}
	body := rest[:end]
	// The script generates the two keys at run time; stand in for them with
	// valid 32-byte values so the parser is what is being tested.
	body = regexp.MustCompile(`\$\(key\)`).ReplaceAllString(body,
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if _, err := Parse([]byte(body)); err != nil {
		t.Fatalf("the smoke script config no longer validates: %v", err)
	}
}
