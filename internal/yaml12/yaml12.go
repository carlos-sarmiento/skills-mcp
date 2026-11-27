// Package yaml12 checks YAML against the YAML 1.2 specification with the
// same parser agent clients agents use (the yaml npm package by eemeli), run inside the
// pure-Go goja JavaScript engine.
//
// Go's YAML libraries accept documents YAML 1.2 forbids. gopkg.in/yaml.v3
// and goccy/go-yaml both take the yaml-test-suite error case QB6E, a quoted
// scalar continued on an unindented line, which is how poster-image broke:
// skills-mcp served it and agents rejected it. Checking with the agents' own
// parser makes "skills-mcp accepts it" mean "agents can load it".
//
// The bundle is generated from js/ with a pinned yaml version; see
// generate.sh. Values are still decoded with yaml.v3 elsewhere; this package
// only answers whether the text is valid YAML 1.2.
package yaml12

//go:generate ./generate.sh

import (
	_ "embed"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed yaml.bundle.js
var bundle string

// MaxBytes bounds the input checked; front matter is far smaller.
const MaxBytes = 1 << 20

// timeout bounds one check so a pathological document cannot stall
// discovery. A variable so tests can shorten it.
var timeout = 5 * time.Second

type engine struct {
	vm      *goja.Runtime
	check   func(string) []string
	version string
}

var (
	mu      sync.Mutex
	eng     *engine
	initErr error
)

func load() (*engine, error) {
	if eng != nil || initErr != nil {
		return eng, initErr
	}
	vm := goja.New()
	if _, err := vm.RunString(bundle); err != nil {
		initErr = fmt.Errorf("yaml12: load bundle: %w", err)
		return nil, initErr
	}
	obj := vm.Get("yaml12").ToObject(vm)
	e := &engine{vm: vm, version: obj.Get("version").String()}
	if err := vm.ExportTo(obj.Get("check"), &e.check); err != nil {
		initErr = fmt.Errorf("yaml12: bind check: %w", err)
		return nil, initErr
	}
	eng = e
	return eng, nil
}

// Check returns the YAML 1.2 errors in src, or nil when it is valid. An
// error return means the check itself could not run (not that src is
// invalid); callers should treat that as a failed check.
func Check(src string) (problems []string, err error) {
	if len(src) > MaxBytes {
		return nil, fmt.Errorf("yaml12: input is larger than %d bytes", MaxBytes)
	}
	mu.Lock()
	defer mu.Unlock()
	e, err := load()
	if err != nil {
		return nil, err
	}
	fired := make(chan struct{})
	timer := time.AfterFunc(timeout, func() {
		e.vm.Interrupt("timeout")
		close(fired)
	})
	defer func() {
		// If the timer already fired, wait for its Interrupt to land before
		// clearing it; otherwise a late Interrupt would abort the next check.
		if !timer.Stop() {
			<-fired
		}
		e.vm.ClearInterrupt()
		if r := recover(); r != nil {
			problems, err = nil, fmt.Errorf("yaml12: check failed: %v", r)
		}
	}()
	return e.check(src), nil
}

// Version is the yaml package version the bundle was built from.
func Version() (string, error) {
	mu.Lock()
	defer mu.Unlock()
	e, err := load()
	if err != nil {
		return "", err
	}
	return e.version, nil
}
