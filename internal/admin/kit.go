package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
)

// KitImport is the result of importing Kit package files.
type KitImport struct {
	DryRun bool `json:"dry_run"`
	// Agents maps agent ID (package file name) to the skill keys assigned.
	Agents map[string][]string `json:"agents"`
	// Skipped lists skills owned by other repositories (out of scope:
	// they are served by their own MCP servers) as "<repo>: <skill>".
	Skipped []string `json:"skipped"`
	// Missing lists skills the package names but the source does not have.
	Missing []string `json:"missing"`
}

type kitPackage struct {
	Includes []string `yaml:"includes"`
	Install  []struct {
		Source string   `yaml:"source"`
		Ref    string   `yaml:"ref"`
		Skills []string `yaml:"skills"`
	} `yaml:"install"`
}

// repoKey reduces a git URL (https or ssh, with an optional //subdir) to
// "host/owner/repo".
func repoKey(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		if j := strings.Index(raw[i+3:], "//"); j >= 0 {
			raw = raw[:i+3+j]
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	return strings.ToLower(u.Hostname() + "/" + p)
}

// ImportKitPackages reads packages/*.yaml at the head of a source that is
// the Kit skills repository and assigns each agent's skills from that
// source. Files that other files include (such as agent-baseline) are not
// agents. Existing assignments are kept.
func (s *Service) ImportKitPackages(ctx context.Context, by, sourceID string, dryRun bool) (KitImport, error) {
	src, err := s.Store.GetSource(ctx, sourceID)
	if err != nil {
		return KitImport{}, err
	}
	st, err := s.Store.GetState(ctx, sourceID)
	if err != nil {
		return KitImport{}, err
	}
	if st.HeadSHA == "" {
		return KitImport{}, fmt.Errorf("%w: source %s has not been synced yet", engine.ErrInvalid, sourceID)
	}
	dir := filepath.Join(s.Engine.Git.SnapshotDir(sourceID, st.HeadSHA), "packages")
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil || len(files) == 0 {
		return KitImport{}, fmt.Errorf("%w: source %s has no packages/*.yaml", engine.ErrInvalid, sourceID)
	}
	pkgs := map[string]kitPackage{}
	included := map[string]bool{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return KitImport{}, err
		}
		var p kitPackage
		if err := yaml.Unmarshal(raw, &p); err != nil {
			return KitImport{}, fmt.Errorf("%w: %s: %v", engine.ErrInvalid, filepath.Base(f), err)
		}
		name := strings.TrimSuffix(filepath.Base(f), ".yaml")
		pkgs[name] = p
		for _, inc := range p.Includes {
			included[strings.TrimSuffix(path.Base(inc), ".yaml")] = true
		}
	}
	view, err := s.Engine.Source(ctx, sourceID)
	if err != nil {
		return KitImport{}, err
	}
	have := map[string]bool{}
	for _, sk := range view.Skills {
		have[sk.Name] = true
	}
	self := repoKey(src.URL)
	res := KitImport{DryRun: dryRun, Agents: map[string][]string{}, Skipped: []string{}, Missing: []string{}}
	skipped, missing := map[string]bool{}, map[string]bool{}
	var collect func(name string, seen map[string]bool, out map[string]bool) error
	collect = func(name string, seen map[string]bool, out map[string]bool) error {
		if seen[name] {
			return nil
		}
		seen[name] = true
		p, ok := pkgs[name]
		if !ok {
			return fmt.Errorf("%w: included package %s not found", engine.ErrInvalid, name)
		}
		for _, inc := range p.Includes {
			if err := collect(strings.TrimSuffix(path.Base(inc), ".yaml"), seen, out); err != nil {
				return err
			}
		}
		for _, in := range p.Install {
			repo := repoKey(in.Source)
			for _, sk := range in.Skills {
				switch {
				case repo != self:
					skipped[repo+": "+sk] = true
				case !have[sk]:
					missing[sk] = true
				default:
					out[sourceID+"/"+sk] = true
				}
			}
		}
		return nil
	}
	for name := range pkgs {
		if included[name] {
			continue
		}
		if err := engine.ValidAgent(name); err != nil {
			return KitImport{}, err
		}
		set := map[string]bool{}
		if err := collect(name, map[string]bool{}, set); err != nil {
			return KitImport{}, err
		}
		keys := make([]string, 0, len(set))
		for k := range set {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		res.Agents[name] = keys
	}
	for k := range skipped {
		res.Skipped = append(res.Skipped, k)
	}
	for k := range missing {
		res.Missing = append(res.Missing, k)
	}
	sort.Strings(res.Skipped)
	sort.Strings(res.Missing)
	if dryRun {
		return res, nil
	}
	var errs []error
	for agent, keys := range res.Agents {
		if len(keys) == 0 {
			continue
		}
		if err := s.Engine.Assign(ctx, agent, keys, by); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", agent, err))
		}
	}
	s.Store.Audit(ctx, by, "import_kit_packages", map[string]any{"source": sourceID, "commit": st.HeadSHA, "agents": len(res.Agents)})
	return res, errors.Join(errs...)
}
