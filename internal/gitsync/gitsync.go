// Package gitsync keeps a bare mirror per source and extracts immutable
// snapshots of single commits. It runs the git CLI with argument lists
// (never a shell) and passes tokens to git only through an askpass helper
// that reads them from the child's environment.
package gitsync

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MaxSnapshotBytes bounds the regular-file bytes extracted from one commit.
const MaxSnapshotBytes = 256 << 20

var (
	shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	idRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
)

// Git runs git for one cache directory.
type Git struct {
	Dir     string        // cache root: mirrors/ and snapshots/ live here
	Timeout time.Duration // per git command
	askpass string
}

// New prepares the cache directories and the askpass helper.
func New(dir string, timeout time.Duration) (*Git, error) {
	for _, d := range []string{"mirrors", "snapshots", "bin"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	askpass := filepath.Join(dir, "bin", "askpass")
	// Username prompts get a fixed name (GitHub wants x-access-token;
	// Forgejo accepts any name with a token); password prompts get the
	// token from the environment of this one git child.
	script := "#!/bin/sh\ncase \"$1\" in\n*sername*) printf '%s\\n' x-access-token ;;\n*) printf '%s\\n' \"$SKILLS_MCP_GIT_TOKEN\" ;;\nesac\n"
	if err := os.WriteFile(askpass, []byte(script), 0o700); err != nil {
		return nil, err
	}
	return &Git{Dir: dir, Timeout: timeout, askpass: askpass}, nil
}

func (g *Git) run(ctx context.Context, dir, token string, stdout io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "credential.helper=", "-c", "core.askPass=" + g.askpass,
		"-c", "protocol.file.allow=user", "-c", "http.followRedirects=initial",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + g.Dir, "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ASKPASS=" + g.askpass, "LC_ALL=C",
	}
	if token != "" {
		cmd.Env = append(cmd.Env, "SKILLS_MCP_GIT_TOKEN="+token)
	}
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if token != "" {
			msg = strings.ReplaceAll(msg, token, "[token]")
		}
		if len(msg) > 500 {
			msg = msg[:500]
		}
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("git %s: timed out after %s", args[0], g.Timeout)
		}
		return fmt.Errorf("git %s: %v: %s", args[0], err, msg)
	}
	return nil
}

// Head returns the commit SHA of branch on the remote without fetching.
func (g *Git) Head(ctx context.Context, url, branch, token string) (string, error) {
	var out bytes.Buffer
	if err := g.run(ctx, g.Dir, token, &out, "ls-remote", "--", url, "refs/heads/"+branch); err != nil {
		return "", err
	}
	f := strings.Fields(out.String())
	if len(f) < 2 || f[1] != "refs/heads/"+branch {
		return "", fmt.Errorf("branch %q not found", branch)
	}
	if !shaRe.MatchString(f[0]) {
		return "", fmt.Errorf("unexpected ls-remote output")
	}
	return f[0], nil
}

func (g *Git) mirror(id string) string { return filepath.Join(g.Dir, "mirrors", id+".git") }

// Fetch brings branch into the source's bare mirror and returns its SHA.
func (g *Git) Fetch(ctx context.Context, id, url, branch, token string) (string, error) {
	if !idRe.MatchString(id) {
		return "", fmt.Errorf("invalid source id %q", id)
	}
	m := g.mirror(id)
	if _, err := os.Stat(filepath.Join(m, "HEAD")); err != nil {
		if err := os.RemoveAll(m); err != nil {
			return "", err
		}
		if err := g.run(ctx, g.Dir, "", io.Discard, "init", "--bare", "--quiet", m); err != nil {
			return "", err
		}
	}
	ref := "refs/skills-mcp/head"
	if err := g.run(ctx, m, token, io.Discard, "fetch", "--quiet", "--no-tags", "--depth=1", "--force", "--", url, "+refs/heads/"+branch+":"+ref); err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := g.run(ctx, m, "", &out, "rev-parse", "--verify", ref+"^{commit}"); err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out.String())
	if !shaRe.MatchString(sha) {
		return "", errors.New("unexpected rev-parse output")
	}
	return sha, nil
}

// CommitTime returns the committer date of a commit in the source's mirror.
func (g *Git) CommitTime(ctx context.Context, id, sha string) (time.Time, error) {
	if !idRe.MatchString(id) || !shaRe.MatchString(sha) {
		return time.Time{}, fmt.Errorf("invalid source id or commit")
	}
	var out bytes.Buffer
	if err := g.run(ctx, g.mirror(id), "", &out, "show", "-s", "--format=%ct", sha); err != nil {
		return time.Time{}, err
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(out.String()), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("unexpected commit date %q", strings.TrimSpace(out.String()))
	}
	return time.Unix(sec, 0).UTC(), nil
}

// SnapshotDir is where Snapshot puts a commit.
func (g *Git) SnapshotDir(id, sha string) string {
	return filepath.Join(g.Dir, "snapshots", id, sha)
}

// Snapshot extracts commit sha of the source's mirror into SnapshotDir, once.
// Only directories and regular files are written; symlinks, submodules and
// anything escaping the root are dropped.
func (g *Git) Snapshot(ctx context.Context, id, sha string) (string, error) {
	if !idRe.MatchString(id) || !shaRe.MatchString(sha) {
		return "", errors.New("invalid source id or sha")
	}
	final := g.SnapshotDir(id, sha)
	if _, err := os.Stat(final); err == nil {
		return final, nil
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(final), ".tmp-"+sha[:12]+"-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		err := g.run(ctx, g.mirror(id), "", pw, "archive", "--format=tar", sha)
		pw.CloseWithError(err)
		errc <- err
	}()
	xerr := extract(pr, tmp)
	if xerr == nil {
		// The tar end marker can precede git's trailing padding; drain it
		// so git exits cleanly.
		_, xerr = io.Copy(io.Discard, pr)
	}
	pr.CloseWithError(xerr)
	if gerr := <-errc; gerr != nil && xerr == nil {
		xerr = gerr
	}
	if xerr != nil {
		return "", xerr
	}
	if err := os.Rename(tmp, final); err != nil {
		if _, serr := os.Stat(final); serr == nil {
			return final, nil // another sync won the race
		}
		return "", err
	}
	return final, nil
}

func extract(r io.Reader, root string) error {
	tr := tar.NewReader(r)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(h.Name))
		if name == "." || filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			continue
		}
		dst := filepath.Join(root, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			total += h.Size
			if total > MaxSnapshotBytes {
				return fmt.Errorf("commit is larger than %d bytes", MaxSnapshotBytes)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, h.Size))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}

// Prune removes snapshots of a source except keep, and the whole source
// directory (mirror and snapshots) when keep is nil and remove is true.
func (g *Git) Prune(id string, keep []string, remove bool) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("invalid source id %q", id)
	}
	dir := filepath.Join(g.Dir, "snapshots", id)
	if remove {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		return os.RemoveAll(g.mirror(id))
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	k := map[string]bool{}
	for _, s := range keep {
		k[s] = true
	}
	var errs []error
	for _, e := range ents {
		if !k[e.Name()] {
			errs = append(errs, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// Snapshots lists the snapshot SHAs present for a source, sorted.
func (g *Git) Snapshots(id string) []string {
	ents, _ := os.ReadDir(filepath.Join(g.Dir, "snapshots", id))
	var out []string
	for _, e := range ents {
		if shaRe.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
