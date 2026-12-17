// Package claudecode keeps Claude Code for runs on an agent's host. Claude
// Code is Anthropic's proprietary program, so no Foreman image carries it:
// the agent downloads it from Anthropic's release host, checks it against the
// release manifest, and lends it to each run read-only.
//
// What the agent downloads follows the server's setting: a channel (stable,
// latest), which it checks every refresh interval and downloads ahead of
// runs, or an exact version. A run takes the newest verified copy; when the
// channel's newest release is still downloading, the run takes the one before
// it instead of waiting. A release that twice fails to start Claude Code is
// passed over for the one before it until the agent restarts.
package claudecode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/aurimasniekis/go-x/claude/dist"
	"github.com/moby/moby/api/types/mount"
)

// Targets besides a channel or an exact version.
const (
	// Image runs the Claude Code the image has; the agent downloads nothing.
	Image = "image"
	// Default is the setting of a new installation.
	Default = dist.ChannelStable
)

// ContainerDir is where runs see the agent's directory.
const ContainerDir = "/opt/foreman/claude-code"

// EnvBinary tells the runner which Claude Code to start.
const EnvBinary = "FOREMAN_CLAUDE_CODE"

// Valid reports whether target is a setting the agent understands.
func Valid(target string) bool { return target == Image || dist.ValidTarget(target) }

// Lent is the Claude Code one run uses.
type Lent struct {
	Version string `json:"version"`
	// Requested is the setting: a channel or an exact version.
	Requested string `json:"requested"`
	// Note says why Version is not the newest release of the channel.
	Note string `json:"note,omitempty"`
	// Path is the program inside the container.
	Path  string      `json:"path"`
	Mount mount.Mount `json:"-"`
}

// failuresToSkip is how many runs in a row a release may fail to start in
// before runs take the one before it.
const failuresToSkip = 2

// Keeper keeps the releases of one agent.
type Keeper struct {
	m      *dist.Manager
	runDir string // what runs see: <dir>/run/<version>/claude
	mount  mount.Mount
	log    *slog.Logger

	mu       sync.Mutex
	want     string
	restart  chan struct{}
	failures map[string]int
	skipped  map[string]bool
}

// Options configure a Keeper.
type Options struct {
	// Dir is the agent's directory, absolute.
	Dir string
	// Source is how Docker reaches Dir: an absolute path on the Docker host
	// (empty: Dir itself), or the name of a volume that holds it.
	Source string
	// Arch is the Docker host's architecture, as Docker reports it.
	Arch string
	Log  *slog.Logger
	// Dist adds options of the release cache, for tests.
	Dist []dist.Option
}

// Platform is the release platform of a Docker host's architecture. Runs use
// glibc images.
func Platform(arch string) (string, error) {
	switch arch {
	case "x86_64", "amd64":
		return "linux-x64", nil
	case "aarch64", "arm64":
		return "linux-arm64", nil
	}
	return "", fmt.Errorf("Claude Code has no release for %s Docker hosts", arch) //nolint:staticcheck // a product name
}

// New opens the directory.
func New(o Options) (*Keeper, error) {
	if !filepath.IsAbs(o.Dir) {
		return nil, fmt.Errorf("the Claude Code directory must be absolute, not %q", o.Dir)
	}
	platform, err := Platform(o.Arch)
	if err != nil {
		return nil, err
	}
	log := o.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	// Runs read the directory as another user, through its run part only.
	if err := os.MkdirAll(o.Dir, 0o755); err != nil { //nolint:gosec // runs must read it
		return nil, err
	}
	run := filepath.Join(o.Dir, "run")
	if err := os.MkdirAll(run, 0o755); err != nil { //nolint:gosec // runs must read it
		return nil, err
	}
	if err := os.Chmod(o.Dir, 0o755); err != nil { //nolint:gosec // runs must read it
		return nil, err
	}
	opts := append([]dist.Option{dist.WithPlatform(platform), dist.WithLogger(log)}, o.Dist...)
	m, err := dist.New(filepath.Join(o.Dir, "dist"), opts...)
	if err != nil {
		return nil, err
	}
	mnt := mount.Mount{Type: mount.TypeBind, Source: o.Dir, Target: ContainerDir, ReadOnly: true}
	switch src := o.Source; {
	case src == "":
	case filepath.IsAbs(src):
		mnt.Source = src
	default:
		mnt = mount.Mount{Type: mount.TypeVolume, Source: src, Target: ContainerDir, ReadOnly: true,
			VolumeOptions: &mount.VolumeOptions{NoCopy: true}}
	}
	return &Keeper{
		m: m, runDir: run, mount: mnt, log: log,
		restart: make(chan struct{}, 1), failures: map[string]int{}, skipped: map[string]bool{},
	}, nil
}

// Close stops downloads.
func (k *Keeper) Close() { k.m.Close() }

// Want sets what to keep ready, from the server's setting.
func (k *Keeper) Want(target string) {
	if !Valid(target) {
		return
	}
	k.mu.Lock()
	changed := k.want != target
	k.want = target
	k.mu.Unlock()
	if changed {
		select {
		case k.restart <- struct{}{}:
		default:
		}
	}
}

// Run keeps the wanted release downloaded and removes old ones until ctx
// ends. An unreachable release host is retried; it never ends Run.
func (k *Keeper) Run(ctx context.Context) {
	gc := time.NewTicker(time.Hour)
	defer gc.Stop()
	for ctx.Err() == nil {
		k.mu.Lock()
		want := k.want
		k.mu.Unlock()
		pctx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			switch {
			case dist.ValidChannel(want):
				k.m.Run(pctx, want)
			case dist.ValidVersion(want):
				k.m.Prefetch(dist.Version(want))
			}
		}()
	wait:
		for {
			select {
			case <-ctx.Done():
				break wait
			case <-k.restart:
				break wait
			case <-gc.C:
				k.collect(ctx, want)
			}
		}
		stop()
		<-done
	}
}

// collect removes releases beyond the newest few, keeping those in use.
func (k *Keeper) collect(ctx context.Context, want string) {
	var pinned []dist.Version
	if dist.ValidVersion(want) {
		pinned = append(pinned, dist.Version(want))
	}
	removed, err := k.m.GC(ctx, pinned, nil)
	if err != nil {
		k.log.Warn("remove old Claude Code releases", "error", err)
	}
	for _, v := range removed {
		k.log.Info("removed an old Claude Code release", "version", v)
	}
	held := map[string]bool{}
	for _, v := range k.m.Held() {
		held[string(v)] = true
	}
	for _, inst := range k.m.Installed() {
		held[string(inst.Version)] = true
	}
	entries, _ := os.ReadDir(k.runDir)
	for _, e := range entries {
		if !held[e.Name()] && dist.ValidVersion(e.Name()) {
			if err := os.RemoveAll(filepath.Join(k.runDir, e.Name())); err != nil {
				k.log.Warn("remove an old Claude Code release", "version", e.Name(), "error", err)
			}
		}
	}
}

// Lend finds the Claude Code a run uses and keeps it until release is
// called. It waits for a download only when no release is ready.
func (k *Keeper) Lend(ctx context.Context, target string) (Lent, func(), error) {
	if !dist.ValidTarget(target) {
		return Lent{}, nil, fmt.Errorf("%q is not a Claude Code channel or version", target)
	}
	res, release, err := k.m.Acquire(ctx, dist.Request{Target: target})
	if err != nil {
		return Lent{}, nil, describe(target, err)
	}
	lent := Lent{Version: string(res.Version), Requested: target, Note: note(res)}
	if k.skip(lent.Version) {
		if older, ok := k.older(lent.Version); ok {
			r2, rel2, err := k.m.Acquire(ctx, dist.Request{Target: string(older)})
			if err == nil {
				release()
				res, release = r2, rel2
				lent.Note = fmt.Sprintf("Claude Code %s failed to start twice; its previous release runs.", lent.Version)
				lent.Version = string(res.Version)
			}
		}
	}
	if err := k.publish(lent.Version, res.Path); err != nil {
		release()
		return Lent{}, nil, fmt.Errorf("prepare Claude Code %s for runs: %w", lent.Version, err)
	}
	lent.Path, lent.Mount = path.Join(ContainerDir, "run", lent.Version, "claude"), k.mount
	return lent, release, nil
}

func describe(target string, err error) error {
	switch {
	case errors.Is(err, dist.ErrNotFound):
		return fmt.Errorf("Anthropic's release host has no Claude Code %s for this host: %w", target, err) //nolint:staticcheck // a product name
	case errors.Is(err, dist.ErrVerify):
		return fmt.Errorf("the download of Claude Code %s did not match its release manifest: %w", target, err) //nolint:staticcheck // a product name
	case errors.Is(err, dist.ErrNoVersion):
		return fmt.Errorf("no Claude Code is downloaded yet and Anthropic's release host is not reachable: %w", err) //nolint:staticcheck // a product name
	}
	return fmt.Errorf("get Claude Code %s: %w", target, err) //nolint:staticcheck // a product name
}

func note(res dist.Resolution) string {
	switch res.Fallback {
	case dist.FallbackPreviousTarget, dist.FallbackOlderCached:
		return fmt.Sprintf("Claude Code %s is still downloading; %s runs meanwhile.", res.Target, res.Version)
	case dist.FallbackLastTarget, dist.FallbackNewestCached:
		return fmt.Sprintf("Anthropic's release host is not reachable; the downloaded Claude Code %s runs.", res.Version)
	}
	return ""
}

// publish makes the release readable by runs: a link to the verified copy
// in a directory that other users may enter, or a copy on another disk.
func (k *Keeper) publish(version, src string) error {
	dir := filepath.Join(k.runDir, version)
	want, err := os.Stat(src)
	if err != nil {
		return err
	}
	// A release never changes once verified, so a copy of its size is it.
	if fi, err := os.Stat(filepath.Join(dir, "claude")); err == nil && fi.Mode().IsRegular() && (os.SameFile(fi, want) || fi.Size() == want.Size()) {
		return nil
	}
	tmp, err := os.MkdirTemp(k.runDir, "."+version+".tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := os.Link(src, filepath.Join(tmp, "claude")); err != nil {
		if err := copyFile(src, filepath.Join(tmp, "claude")); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil { //nolint:gosec // runs must read it
		return err
	}
	_ = os.RemoveAll(dir)
	return os.Rename(tmp, dir)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // the verified cache
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o555) //nolint:gosec // a program runs read
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Started records whether Claude Code of a release started in a run.
func (k *Keeper) Started(version string, ok bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if ok {
		delete(k.failures, version)
		delete(k.skipped, version)
		return
	}
	k.failures[version]++
	if k.failures[version] >= failuresToSkip && !k.skipped[version] {
		k.skipped[version] = true
		k.log.Warn("Claude Code failed to start twice; runs take the release before it", "version", version)
	}
}

func (k *Keeper) skip(version string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.skipped[version]
}

// older is the newest downloaded release before version that is not passed
// over.
func (k *Keeper) older(version string) (dist.Version, bool) {
	for _, inst := range k.m.Installed() {
		if dist.CompareVersions(inst.Version, dist.Version(version)) < 0 && !k.skip(string(inst.Version)) {
			return inst.Version, true
		}
	}
	return "", false
}

// Versions lists the downloaded releases, newest first.
func (k *Keeper) Versions() []string {
	var out []string
	for _, inst := range k.m.Installed() {
		out = append(out, string(inst.Version))
	}
	return out
}
