// Package sandbox runs containers for runs with Docker. It decides what a
// container may do; nothing a task configures can weaken that.
package sandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"

	"github.com/aurimasniekis/go-foreman/internal/bridge"
	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// Labels of everything Foreman creates.
const (
	LabelAgent   = "dev.foreman.agent"
	LabelRun     = "dev.foreman.run"
	LabelAttempt = "dev.foreman.attempt"
	LabelName    = "dev.foreman.name"
	// LabelClaudeCode is the version of Claude Code the agent lent the run.
	LabelClaudeCode = "dev.foreman.claude-code"
)

// User is the user every container runs as, whatever its image says.
const User = "10001:10001"

const (
	runnerPath  = "/usr/local/bin/foreman-runner"
	networkName = "foreman-runs"
	privateMB   = 64
)

// Docker is a connection to one Docker engine.
type Docker struct {
	api   *client.Client
	agent string
	log   *slog.Logger
	quota bool
}

// Host describes the engine.
type Host struct {
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	CPUMillis    int64  `json:"cpu_millis"`
	MemoryMB     int64  `json:"memory_mb"`
	DockerEngine string `json:"docker_engine"`
	Storage      string `json:"storage"`
	// DiskQuota is true when the storage driver enforces disk limits. Other
	// hosts check the size while the run works.
	DiskQuota bool `json:"disk_quota"`
}

// Open connects to the engine the environment names. agent marks what
// belongs to this worker, so that several can share an engine.
func Open(ctx context.Context, agent string, log *slog.Logger) (*Docker, Host, error) {
	api, err := client.New(client.FromEnv)
	if err != nil {
		return nil, Host{}, err
	}
	info, err := api.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, Host{}, fmt.Errorf("docker is not reachable: %w", err)
	}
	if info.Info.OSType != "linux" {
		return nil, Host{}, fmt.Errorf("docker runs %s containers; Foreman needs linux", info.Info.OSType)
	}
	d := &Docker{api: api, agent: agent, log: log}
	d.quota = quotaSupported(info.Info.Driver, info.Info.DriverStatus)
	return d, Host{
		OS: info.Info.OperatingSystem, Arch: info.Info.Architecture,
		CPUMillis: int64(info.Info.NCPU) * 1000, MemoryMB: info.Info.MemTotal >> 20,
		DockerEngine: info.Info.ServerVersion, Storage: info.Info.Driver, DiskQuota: d.quota,
	}, nil
}

// quotaSupported knows the one common driver whose status tells. The daemon
// refuses a size option it cannot enforce, so a wrong answer is never silent.
func quotaSupported(driver string, status [][2]string) bool {
	if driver == "btrfs" || driver == "zfs" {
		return true
	}
	return driver == "overlay2" &&
		slices.Contains(status, [2]string{"Backing Filesystem", "xfs"}) && slices.Contains(status, [2]string{"Project Quota", "true"})
}

// Close ends the connection.
func (d *Docker) Close() error { return d.api.Close() }

// Image is a resolved image.
type Image struct {
	Ref    string `json:"ref"`
	ID     string `json:"id"`
	Digest string `json:"digest,omitempty"` // repository digest, when it came from a registry
	Arch   string `json:"arch"`
}

// Login is an account at a registry.
type Login struct{ Username, Password string }

// Pull makes the image available and says exactly which one it is. progress
// gets short messages about a download.
func (d *Docker) Pull(ctx context.Context, ref, policy string, login *Login, progress func(string)) (Image, error) {
	img, err := d.inspect(ctx, ref)
	switch {
	case err == nil && policy != "always":
		return img, nil
	case err != nil && !errdefs.IsNotFound(err):
		return Image{}, err
	case err != nil && policy == "never":
		return Image{}, fmt.Errorf("the image %s is not on this host and the task never pulls", ref)
	}
	opts := client.ImagePullOptions{}
	if login != nil {
		b, err := json.Marshal(registry.AuthConfig{Username: login.Username, Password: login.Password}) //nolint:gosec // how Docker takes registry credentials
		if err != nil {
			return Image{}, err
		}
		opts.RegistryAuth = base64.URLEncoding.EncodeToString(b)
	}
	progress("Pulling " + ref)
	res, err := d.api.ImagePull(ctx, ref, opts)
	if err == nil {
		err = res.Wait(ctx)
	}
	if err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref, err)
	}
	return d.inspect(ctx, ref)
}

func (d *Docker) inspect(ctx context.Context, ref string) (Image, error) {
	res, err := d.api.ImageInspect(ctx, ref)
	if err != nil {
		return Image{}, err
	}
	img := Image{Ref: ref, ID: res.ID, Arch: res.Architecture}
	if len(res.RepoDigests) > 0 {
		img.Digest = res.RepoDigests[0]
	}
	return img, nil
}

// Request is a container to start.
type Request struct {
	RunID, AttemptID, Name string
	Image                  Image
	Spec                   spec.Container
	// ClaudeCode is the agent's Claude Code for the run; nil: the image's.
	ClaudeCode *claudecode.Lent
	// CgroupParent is the cgroup the container is created under; empty: the
	// engine's default.
	CgroupParent string
}

// Start creates and starts the container.
func (d *Docker) Start(ctx context.Context, r Request) (id string, err error) {
	if r.Spec.Network.Policy == spec.NetworkFull {
		if err := d.ensureNetwork(ctx); err != nil {
			return "", err
		}
	}
	cfg, host, err := configure(r, d.agent, d.quota)
	if err != nil {
		return "", err
	}
	res, err := d.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:       "foreman-" + strings.ToLower(r.AttemptID),
		Config:     cfg,
		HostConfig: host,
	})
	if err != nil {
		if r.CgroupParent != "" {
			err = fmt.Errorf("%w (cgroup parent %q)", err, r.CgroupParent)
		}
		return "", fmt.Errorf("create the container: %w", err)
	}
	for _, w := range res.Warnings {
		// Docker warns instead of failing when it cannot apply a limit.
		if strings.Contains(strings.ToLower(w), "limit") {
			return "", errors.Join(fmt.Errorf("a limit cannot be enforced on this host: %s", w), d.Remove(ctx, res.ID))
		}
		d.log.Warn("docker", "warning", w)
	}
	if _, err := d.api.ContainerStart(ctx, res.ID, client.ContainerStartOptions{}); err != nil {
		return "", errors.Join(fmt.Errorf("start the container: %w", err), d.Remove(ctx, res.ID))
	}
	return res.ID, nil
}

// ensureNetwork creates the bridge for runs with full access. Containers on
// it cannot reach each other.
func (d *Docker) ensureNetwork(ctx context.Context) error {
	if _, err := d.api.NetworkInspect(ctx, networkName, client.NetworkInspectOptions{}); err == nil || !errdefs.IsNotFound(err) {
		return err
	}
	_, err := d.api.NetworkCreate(ctx, networkName, client.NetworkCreateOptions{
		Driver: "bridge", Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"},
	})
	if errdefs.IsConflict(err) || errdefs.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// Dial connects to a socket of the container's runner.
func (d *Docker) Dial(ctx context.Context, id, socket string) (net.Conn, error) {
	ex, err := d.api.ExecCreate(ctx, id, client.ExecCreateOptions{
		User: User, AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: []string{runnerPath, "connect", socket},
	})
	if err != nil {
		return nil, err
	}
	// ctx ends an attach that Docker does not answer. It does not bound the
	// connection, which outlives the call that dialled it.
	att, err := d.api.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, err
	}
	out, in := io.Pipe()
	go func() {
		var stderr strings.Builder
		_, err := stdcopy.StdCopy(in, &limited{w: &stderr, left: 4000}, att.Reader)
		if err == nil {
			err = io.EOF
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			d.log.Debug("runner connection ended", "socket", socket, "stderr", msg)
		}
		_ = in.CloseWithError(err)
	}()
	return bridge.Stream(out, att.Conn, func() error { att.Close(); return out.Close() }), nil
}

type limited struct {
	w    io.Writer
	left int
}

func (l *limited) Write(b []byte) (int, error) {
	if n := min(len(b), l.left); n > 0 {
		_, _ = l.w.Write(b[:n])
		l.left -= n
	}
	return len(b), nil
}

// State of a container.
type State struct {
	Exists, Running, OOMKilled bool
	ExitCode                   int
}

// Inspect says whether the container still works.
func (d *Docker) Inspect(ctx context.Context, id string) (State, error) {
	res, err := d.api.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if errdefs.IsNotFound(err) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	s := res.Container.State
	return State{Exists: true, Running: s.Running, OOMKilled: s.OOMKilled, ExitCode: s.ExitCode}, nil
}

// Logs returns the end of what the runner printed.
func (d *Docker) Logs(ctx context.Context, id string) (string, error) {
	rc, err := d.api.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: "2000"})
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	var b strings.Builder
	_, err = stdcopy.StdCopy(&b, &b, io.LimitReader(rc, 4<<20))
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return b.String(), err
}

// Stats is the current use of a container.
type Stats struct {
	CPUMillis int64 `json:"cpu_millis"`
	MemoryMB  int64 `json:"memory_mb"`
	PIDs      int64 `json:"pids"`
}

// Stats measures for about a second.
func (d *Docker) Stats(ctx context.Context, id string) (Stats, error) {
	res, err := d.api.ContainerStats(ctx, id, client.ContainerStatsOptions{IncludePreviousSample: true})
	if err != nil {
		return Stats{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var s container.StatsResponse
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		return Stats{}, err
	}
	out := Stats{MemoryMB: int64(s.MemoryStats.Usage >> 20), PIDs: int64(s.PidsStats.Current)} //nolint:gosec // far below the limit
	if cache, ok := s.MemoryStats.Stats["inactive_file"]; ok && cache < s.MemoryStats.Usage {
		out.MemoryMB = int64((s.MemoryStats.Usage - cache) >> 20) //nolint:gosec // far below the limit
	}
	cpu := float64(s.CPUStats.CPUUsage.TotalUsage) - float64(s.PreCPUStats.CPUUsage.TotalUsage)
	if wall := s.Read.Sub(s.PreRead); wall > 0 && cpu > 0 {
		out.CPUMillis = int64(cpu / float64(wall) * 1000)
	}
	return out, nil
}

// CopyOut reads a directory of the container as a tar stream.
func (d *Docker) CopyOut(ctx context.Context, id, dir string) (io.ReadCloser, error) {
	res, err := d.api.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: dir})
	if err != nil {
		return nil, err
	}
	return res.Content, nil
}

// Remove stops and deletes the container with its volumes.
func (d *Docker) Remove(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_, err := d.api.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// Container is one this agent started, perhaps before it was restarted.
type Container struct {
	ID, RunID, AttemptID string
	Running              bool
}

// List finds the agent's containers.
func (d *Docker) List(ctx context.Context) ([]Container, error) {
	res, err := d.api.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: client.Filters{}.Add("label", LabelAgent+"="+d.agent)})
	if err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(res.Items))
	for _, c := range res.Items {
		out = append(out, Container{ID: c.ID, RunID: c.Labels[LabelRun], AttemptID: c.Labels[LabelAttempt], Running: c.State == container.StateRunning})
	}
	return out, nil
}

// configure builds the container of a run. Whatever the spec asks, it is
// never privileged, has no Docker socket and no host mount but the agent's
// read-only Claude Code, drops every capability, cannot gain privileges, runs
// as the image's unprivileged user and has its CPU, memory and process limits
// set.
func configure(r Request, agent string, quota bool) (*container.Config, *container.HostConfig, error) {
	// Docker reads a zero limit as none; the server never sends one, and a
	// run without limits is refused rather than started.
	c := r.Spec
	if c.CPUMillis <= 0 || c.MemoryMB <= 0 || c.PIDs <= 0 || c.TmpMB <= 0 || (quota && c.DiskMB <= 0) {
		return nil, nil, fmt.Errorf("the run has no CPU, memory, process or disk limit (cpu_millis %d, memory_mb %d, pids %d, tmp_mb %d, disk_mb %d)", c.CPUMillis, c.MemoryMB, c.PIDs, c.TmpMB, c.DiskMB)
	}
	env := maps.Clone(r.Spec.Env)
	if env == nil {
		env = map[string]string{}
	}
	mode := container.NetworkMode("none")
	switch r.Spec.Network.Policy {
	case spec.NetworkGateway, "":
	case spec.NetworkAllowlist:
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env[k] = "http://" + runner.GatewayAddr
		}
		env["NO_PROXY"], env["no_proxy"] = "127.0.0.1,localhost", "127.0.0.1,localhost"
	case spec.NetworkFull:
		mode = networkName
	default:
		return nil, nil, fmt.Errorf("unknown network policy %q", r.Spec.Network.Policy)
	}
	env["HOME"] = runner.Home
	delete(env, claudecode.EnvBinary)
	if cc := r.ClaudeCode; cc != nil {
		env[claudecode.EnvBinary] = cc.Path
	}
	list := make([]string, 0, len(env))
	for k, v := range env {
		list = append(list, k+"="+v)
	}
	slices.Sort(list)

	owned := fmt.Sprintf("uid=10001,gid=10001,mode=0700,nosuid,nodev,size=%dm", privateMB)
	memory := r.Spec.MemoryMB << 20
	host := &container.HostConfig{
		NetworkMode:    mode,
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges"},
		IpcMode:        "private",
		CgroupnsMode:   "private",
		Init:           new(true),
		ReadonlyRootfs: !quota,
		Tmpfs: map[string]string{
			"/run/foreman": owned,
			"/tmp":         fmt.Sprintf("mode=1777,nosuid,nodev,size=%dm", r.Spec.TmpMB),
		},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "5m", "max-file": "2"}},
		Resources: container.Resources{
			NanoCPUs: r.Spec.CPUMillis * 1_000_000,
			Memory:   memory, MemorySwap: memory, // no swap on top
			PidsLimit:    &r.Spec.PIDs,
			CgroupParent: r.CgroupParent,
		},
	}
	if quota {
		host.StorageOpt = map[string]string{"size": fmt.Sprintf("%dm", r.Spec.DiskMB)}
	} else {
		// Volumes take their owner from the image and vanish with the container.
		for _, dir := range []string{"/workspace", "/output", "/foreman", "/var/lib/foreman", "/memory", "/storage"} {
			host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeVolume, Target: dir})
		}
	}
	cfg := &container.Config{
		Image: r.Image.ID, User: User, Env: list, WorkingDir: "/workspace",
		Entrypoint: []string{runnerPath}, Cmd: []string{"run"},
		Labels: map[string]string{LabelAgent: agent, LabelRun: r.RunID, LabelAttempt: r.AttemptID, LabelName: r.Name},
	}
	// The one mount from outside the container: the agent's Claude Code,
	// read-only, at a place the agent chose.
	if cc := r.ClaudeCode; cc != nil {
		if cc.Mount.Target != claudecode.ContainerDir || !cc.Mount.ReadOnly || !strings.HasPrefix(cc.Path, claudecode.ContainerDir+"/") {
			return nil, nil, fmt.Errorf("the Claude Code of the run is not where runs read it: %s", cc.Path)
		}
		host.Mounts = append(host.Mounts, cc.Mount)
		cfg.Labels[LabelClaudeCode] = cc.Version
	}
	return cfg, host, nil
}
