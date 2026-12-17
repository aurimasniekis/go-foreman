package claudecode_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/claude/dist"
	"github.com/aurimasniekis/go-x/claude/dist/disttest"
	"github.com/moby/moby/api/types/mount"

	"github.com/aurimasniekis/go-foreman/internal/claudecode"
)

// brokenOnMacOS: go-x claude/dist v0.1.0 cannot install a release on
// macOS, which refuses to rename a read-only directory. Agents run on Linux;
// the fix is in go-x's next release.
func brokenOnMacOS(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return
	}
	info, _ := debug.ReadBuildInfo()
	for _, m := range info.Deps {
		if m.Path == "github.com/aurimasniekis/go-x/claude/dist" && m.Version == "v0.1.0" && m.Replace == nil {
			t.Skip("go-x claude/dist v0.1.0 cannot install on macOS")
		}
	}
}

func keeper(t *testing.T, srv *disttest.Server, source string) (*claudecode.Keeper, string) {
	t.Helper()
	brokenOnMacOS(t)
	dir := t.TempDir()
	t.Cleanup(func() { disttest.MakeWritable(dir) })
	k, err := claudecode.New(claudecode.Options{
		Dir: dir, Source: source, Arch: "x86_64",
		Dist: []dist.Option{dist.WithBaseURL(srv.BaseURL()), dist.WithHTTPClient(srv.Client()), dist.WithRefresh(20 * time.Millisecond)},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(k.Close)
	return k, dir
}

func lend(t *testing.T, k *claudecode.Keeper, target string) claudecode.Lent {
	t.Helper()
	l, release, err := k.Lend(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return l
}

// A run gets the channel's newest release, readable by another user at the
// place runs read it, through a read-only mount.
func TestLendChannel(t *testing.T) {
	srv := disttest.New(t)
	srv.Add("2.1.300", disttest.StubBinary("2.1.300"))
	srv.SetPointer(dist.ChannelStable, "2.1.300")
	k, dir := keeper(t, srv, "")

	l := lend(t, k, dist.ChannelStable)
	if l.Version != "2.1.300" || l.Requested != "stable" || l.Note != "" || l.Path != claudecode.ContainerDir+"/run/2.1.300/claude" {
		t.Fatalf("%+v", l)
	}
	if l.Mount != (mount.Mount{Type: mount.TypeBind, Source: dir, Target: claudecode.ContainerDir, ReadOnly: true}) {
		t.Errorf("mount %+v", l.Mount)
	}
	b, err := os.ReadFile(filepath.Join(dir, "run", "2.1.300", "claude"))
	if err != nil || string(b) != string(disttest.StubBinary("2.1.300")) {
		t.Fatalf("published %q, %v", b, err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "run"), filepath.Join(dir, "run", "2.1.300"), filepath.Join(dir, "run", "2.1.300", "claude")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o005 != 0o005 {
			t.Errorf("%s: others cannot read it: %v %v", p, fi.Mode(), err)
		}
	}
	// The download itself stays private to the agent.
	if fi, err := os.Stat(filepath.Join(dir, "dist")); err != nil || fi.Mode().Perm()&0o007 != 0 {
		t.Errorf("the cache is open to others: %v %v", fi.Mode(), err)
	}

	// A new release: runs keep the one they have until it is downloaded.
	srv.Add("2.1.301", disttest.StubBinary("2.1.301"))
	srv.Hold("2.1.301")
	srv.SetPointer(dist.ChannelStable, "2.1.301")
	time.Sleep(50 * time.Millisecond)
	l = lend(t, k, dist.ChannelStable)
	if l.Version != "2.1.300" || !strings.Contains(l.Note, "2.1.301 is still downloading") {
		t.Fatalf("while downloading: %+v", l)
	}
	srv.Release()
	deadline := time.Now().Add(10 * time.Second)
	for l.Version != "2.1.301" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		l = lend(t, k, dist.ChannelStable)
	}
	if l.Version != "2.1.301" || l.Note != "" {
		t.Fatalf("after the download: %+v", l)
	}

	// An exact version is what the setting names.
	if l := lend(t, k, "2.1.300"); l.Version != "2.1.300" || l.Requested != "2.1.300" {
		t.Errorf("exact: %+v", l)
	}
	if got := k.Versions(); !slices.Equal(got, []string{"2.1.301", "2.1.300"}) {
		t.Errorf("versions %v", got)
	}
}

// A release that twice fails to start is passed over for the one before it;
// one that starts clears that.
func TestPassOverFailingRelease(t *testing.T) {
	srv := disttest.New(t)
	srv.Add("2.1.300", disttest.StubBinary("2.1.300"))
	srv.Add("2.1.301", disttest.StubBinary("2.1.301"))
	k, _ := keeper(t, srv, "")
	lend(t, k, "2.1.300")
	lend(t, k, "2.1.301")
	srv.SetPointer(dist.ChannelLatest, "2.1.301")

	k.Started("2.1.301", false)
	if l := lend(t, k, dist.ChannelLatest); l.Version != "2.1.301" {
		t.Fatalf("after one failure: %+v", l)
	}
	k.Started("2.1.301", false)
	l := lend(t, k, dist.ChannelLatest)
	if l.Version != "2.1.300" || !strings.Contains(l.Note, "2.1.301 failed to start twice") {
		t.Fatalf("after two failures: %+v", l)
	}
	k.Started("2.1.301", true)
	if l := lend(t, k, dist.ChannelLatest); l.Version != "2.1.301" {
		t.Fatalf("after it started: %+v", l)
	}
}

// Run downloads a new release of the wanted channel before any run asks.
func TestRunPrefetches(t *testing.T) {
	srv := disttest.New(t)
	srv.Add("2.1.300", disttest.StubBinary("2.1.300"))
	srv.SetPointer(dist.ChannelStable, "2.1.300")
	k, _ := keeper(t, srv, "foreman-claude-code")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { k.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	k.Want(dist.ChannelStable)
	waitFor(t, k, "2.1.300")
	srv.Add("2.1.302", disttest.StubBinary("2.1.302"))
	srv.SetPointer(dist.ChannelStable, "2.1.302")
	waitFor(t, k, "2.1.302")

	// A volume is mounted by its name.
	l := lend(t, k, dist.ChannelStable)
	if l.Mount.Type != mount.TypeVolume || l.Mount.Source != "foreman-claude-code" || !l.Mount.ReadOnly || l.Mount.Target != claudecode.ContainerDir {
		t.Errorf("mount %+v", l.Mount)
	}
	// An exact version is downloaded when it is wanted.
	srv.Add("2.1.299", disttest.StubBinary("2.1.299"))
	k.Want("2.1.299")
	waitFor(t, k, "2.1.299")
}

func waitFor(t *testing.T, k *claudecode.Keeper, version string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(k.Versions(), version) {
		if time.Now().After(deadline) {
			t.Fatalf("%s was not downloaded: %v", version, k.Versions())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSettings(t *testing.T) {
	for _, ok := range []string{"stable", "latest", "image", "2.1.351"} {
		if !claudecode.Valid(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "next", "2.1", "v2.1.351", "../x"} {
		if claudecode.Valid(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	for arch, want := range map[string]string{"x86_64": "linux-x64", "aarch64": "linux-arm64", "arm64": "linux-arm64"} {
		if got, err := claudecode.Platform(arch); got != want || err != nil {
			t.Errorf("%s: %q %v", arch, got, err)
		}
	}
	if _, err := claudecode.Platform("s390x"); err == nil {
		t.Error("s390x has a platform")
	}
	if _, err := claudecode.New(claudecode.Options{Dir: "relative", Arch: "x86_64"}); err == nil {
		t.Error("a relative directory was accepted")
	}
}
