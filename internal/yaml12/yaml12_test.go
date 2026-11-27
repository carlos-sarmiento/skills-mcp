package yaml12

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestVersionMatchesPinnedPackage(t *testing.T) {
	raw, err := os.ReadFile("js/package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatal(err)
	}
	got, err := Version()
	if err != nil {
		t.Fatal(err)
	}
	if want := pkg.Dependencies["yaml"]; got != want {
		t.Fatalf("bundle is yaml %s, js/package.json pins %s; run go generate ./internal/yaml12", got, want)
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name, src string
		bad       bool
	}{
		{"plain mapping", "name: demo\ndescription: Does a thing.\n", false},
		{"indented continuation", "description: \"starts here and\n  wraps here\"\n", false},
		{"folded block", "description: >-\n  one\n  two\n", false},
		// yaml-test-suite QB6E: Go's yaml.v3 accepts this, YAML 1.2 does not.
		{"QB6E unindented quoted continuation", "quoted: \"a\nb\nc\"\n", true},
		// A real description: an unquoted ": " inside a plain scalar.
		{"colon in plain scalar", "description: Diagnose through MCP: health checks\n", true},
		{"duplicate key", "name: a\nname: b\n", true},
		{"tab indentation", "metadata:\n\tkit: x\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			problems, err := Check(c.src)
			if err != nil {
				t.Fatal(err)
			}
			if bad := len(problems) > 0; bad != c.bad {
				t.Fatalf("Check(%q) = %q, want invalid=%v", c.src, problems, c.bad)
			}
		})
	}
}

func TestCheckReportsLine(t *testing.T) {
	problems, err := Check("name: demo\ndescription: \"a\nb\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) == 0 || !strings.Contains(problems[0], "at line 2") {
		t.Fatalf("problems = %q, want a line number", problems)
	}
}

func TestCheckRejectsOversizedInput(t *testing.T) {
	if _, err := Check(strings.Repeat("a", MaxBytes+1)); err == nil {
		t.Fatal("want an error for input over MaxBytes")
	}
}

func TestCheckIsSafeConcurrently(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(bad bool) {
			defer wg.Done()
			src := "name: demo\n"
			if bad {
				src = "quoted: \"a\nb\"\n"
			}
			problems, err := Check(src)
			if err != nil || (len(problems) > 0) != bad {
				t.Errorf("Check(%q) = %q, %v", src, problems, err)
			}
		}(i%2 == 0)
	}
	wg.Wait()
}

func TestTimeoutDoesNotLeakIntoNextCheck(t *testing.T) {
	if _, err := Check("name: warm\n"); err != nil {
		t.Fatal(err)
	}
	old := timeout
	timeout = time.Nanosecond
	big := strings.Repeat("key: value\n", 20000)
	for i := 0; i < 20; i++ {
		Check(big) // may or may not time out; must not poison the VM
	}
	timeout = old
	problems, err := Check("name: demo\n")
	if err != nil || len(problems) != 0 {
		t.Fatalf("check after timeouts = %q, %v; want a clean pass", problems, err)
	}
}
