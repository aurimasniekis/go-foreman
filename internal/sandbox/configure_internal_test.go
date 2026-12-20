package sandbox

import (
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/mount"

	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

func withLimits(policy string) spec.Container {
	return spec.Container{CPUMillis: 1000, MemoryMB: 512, DiskMB: 1024, TmpMB: 64, PIDs: 256, Network: spec.Network{Policy: policy}}
}

// The hard rules for run containers, whatever the task asks for.
func TestRunContainerRules(t *testing.T) {
	for _, policy := range []string{"", spec.NetworkGateway, spec.NetworkAllowlist, spec.NetworkFull} {
		for _, quota := range []bool{false, true} {
			c := withLimits(policy)
			// A task's env cannot move the home directory.
			c.Env = map[string]string{"HOME": "/", "DOCKER_HOST": "unix:///var/run/docker.sock"}
			cfg, host, err := configure(Request{RunID: "run", AttemptID: "att", Spec: c}, "agent", quota)
			if err != nil {
				t.Fatalf("%q quota %v: %v", policy, quota, err)
			}
			name := policy + map[bool]string{true: " with quota", false: ""}[quota]
			if host.Privileged || len(host.CapAdd) > 0 || !slices.Equal(host.CapDrop, []string{"ALL"}) {
				t.Errorf("%s: privileged %v, cap add %v, cap drop %v", name, host.Privileged, host.CapAdd, host.CapDrop)
			}
			if !slices.Contains(host.SecurityOpt, "no-new-privileges") {
				t.Errorf("%s: security options %v", name, host.SecurityOpt)
			}
			if len(host.Binds) > 0 || len(host.VolumesFrom) > 0 || len(host.Devices) > 0 || len(host.DeviceRequests) > 0 {
				t.Errorf("%s: binds %v, volumes from %v, devices %v", name, host.Binds, host.VolumesFrom, host.Devices)
			}
			for _, m := range host.Mounts {
				if m.Type != mount.TypeVolume || m.Source != "" {
					t.Errorf("%s: mount %+v is not an anonymous volume", name, m)
				}
			}
			for _, mode := range []string{string(host.NetworkMode), string(host.PidMode), string(host.IpcMode), string(host.UTSMode), string(host.UsernsMode), string(host.CgroupnsMode)} {
				if mode == "host" || strings.HasPrefix(mode, "container:") {
					t.Errorf("%s: shares a namespace: %q", name, mode)
				}
			}
			if (policy == "" || policy == spec.NetworkGateway || policy == spec.NetworkAllowlist) && host.NetworkMode != "none" {
				t.Errorf("%s: network %q, want none", name, host.NetworkMode)
			}
			if r := host.Resources; r.NanoCPUs <= 0 || r.Memory <= 0 || r.MemorySwap != r.Memory || r.PidsLimit == nil || *r.PidsLimit <= 0 {
				t.Errorf("%s: limits %+v", name, r)
			}
			if cfg.User != User || strings.HasPrefix(cfg.User, "0") || strings.HasPrefix(cfg.User, "root") {
				t.Errorf("%s: user %q", name, cfg.User)
			}
			if !slices.Contains(cfg.Env, "HOME="+runner.Home) || slices.Contains(cfg.Env, "HOME=/") {
				t.Errorf("%s: env %v", name, cfg.Env)
			}
			// Without a disk quota only the anonymous volumes and tmpfs are writable.
			if !quota && !host.ReadonlyRootfs {
				t.Errorf("%s: writable root filesystem without a disk quota", name)
			}
		}
	}
}

func TestRunContainerNeedsLimits(t *testing.T) {
	for _, zero := range []func(*spec.Container){
		func(c *spec.Container) { c.CPUMillis = 0 },
		func(c *spec.Container) { c.MemoryMB = 0 },
		func(c *spec.Container) { c.PIDs = 0 },
		func(c *spec.Container) { c.TmpMB = 0 },
	} {
		c := withLimits(spec.NetworkGateway)
		zero(&c)
		if _, _, err := configure(Request{Spec: c}, "agent", false); err == nil {
			t.Errorf("started without a limit: %+v", c)
		}
	}
	c := withLimits(spec.NetworkGateway)
	c.DiskMB = 0
	if _, _, err := configure(Request{Spec: c}, "agent", true); err == nil {
		t.Error("started without a disk quota where the host has quotas")
	}
	if _, _, err := configure(Request{Spec: withLimits("bridge")}, "agent", false); err == nil {
		t.Error("an unknown network policy was accepted")
	}
}

// The agent's Claude Code is the one mount from outside, and only read-only
// at its own place; a task cannot point the runner elsewhere.
func TestRunContainerClaudeCode(t *testing.T) {
	lent := &claudecode.Lent{
		Version: "2.1.351", Path: claudecode.ContainerDir + "/run/2.1.351/claude",
		Mount: mount.Mount{Type: mount.TypeBind, Source: "/var/cache/foreman-agent/claude-code", Target: claudecode.ContainerDir, ReadOnly: true},
	}
	c := withLimits(spec.NetworkGateway)
	c.Env = map[string]string{claudecode.EnvBinary: "/workspace/claude"}
	cfg, host, err := configure(Request{Spec: c, ClaudeCode: lent}, "agent", false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Env, claudecode.EnvBinary+"="+lent.Path) || slices.Contains(cfg.Env, claudecode.EnvBinary+"=/workspace/claude") {
		t.Errorf("env %v", cfg.Env)
	}
	if cfg.Labels[LabelClaudeCode] != "2.1.351" {
		t.Errorf("labels %v", cfg.Labels)
	}
	var found []mount.Mount
	for _, m := range host.Mounts {
		if m.Type != mount.TypeVolume || m.Source != "" {
			found = append(found, m)
		}
	}
	if len(found) != 1 || found[0] != lent.Mount {
		t.Errorf("mounts from outside %+v", found)
	}
	// Without it a task's value is dropped too.
	cfg, _, err = configure(Request{Spec: c}, "agent", false)
	if err != nil || slices.ContainsFunc(cfg.Env, func(e string) bool { return strings.HasPrefix(e, claudecode.EnvBinary+"=") }) {
		t.Errorf("env %v, %v", cfg.Env, err)
	}
	for _, bad := range []mount.Mount{
		{Type: mount.TypeBind, Source: "/", Target: claudecode.ContainerDir},
		{Type: mount.TypeBind, Source: "/", Target: "/workspace", ReadOnly: true},
	} {
		l := *lent
		l.Mount = bad
		if _, _, err := configure(Request{Spec: c, ClaudeCode: &l}, "agent", false); err == nil {
			t.Errorf("mount %+v was accepted", bad)
		}
	}
}

// The agent's cgroup parent reaches the container; without one, Docker's default stays.
func TestCgroupParent(t *testing.T) {
	for _, parent := range []string{"", "foremanruns.slice"} {
		_, host, err := configure(Request{Spec: withLimits(spec.NetworkFull), CgroupParent: parent}, "agent", false)
		if err != nil {
			t.Fatal(err)
		}
		if host.CgroupParent != parent {
			t.Errorf("cgroup parent %q, want %q", host.CgroupParent, parent)
		}
	}
}
