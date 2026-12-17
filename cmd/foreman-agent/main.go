// Command foreman-agent runs Foreman's tasks in Docker containers on the host
// it runs on. It dials out to the server and needs no open port.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/cli"
	"github.com/aurimasniekis/go-x/logger"

	"github.com/aurimasniekis/go-foreman/internal/agent"
	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/sandbox"
)

//nolint:gochecknoglobals // set by the linker
var version, commit, date string

func main() {
	cli.Main(cli.Dispatch(
		cli.Command{Name: "run", Summary: "take runs from the server and execute them", Run: run},
		cli.VersionCommand(buildinfo.Read("foreman-agent", version, commit, date)),
	), cli.WithName("foreman-agent"))
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func run(ctx context.Context, args []string, _, stderr io.Writer) error {
	fs := flag.NewFlagSet("foreman-agent run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", env("FOREMAN_SERVER", ""), "address of the Foreman server, such as https://foreman.example.com (FOREMAN_SERVER)")
	tokenFile := fs.String("token-file", env("FOREMAN_AGENT_TOKEN_FILE", ""), "`file` holding the agent token (FOREMAN_AGENT_TOKEN_FILE); or set FOREMAN_AGENT_TOKEN")
	name := fs.String("name", env("FOREMAN_AGENT_NAME", ""), "marks this agent's containers when several share one Docker engine (FOREMAN_AGENT_NAME; default the host name)")
	tmp := fs.String("tmp", env("FOREMAN_AGENT_TMP", os.TempDir()), "`directory` for logs while they are uploaded (FOREMAN_AGENT_TMP)")
	level := fs.String("log.level", env("FOREMAN_LOG_LEVEL", "info"), "debug, info, warn or error")
	format := fs.String("log.format", env("FOREMAN_LOG_FORMAT", ""), "json or text")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %w", cli.ErrUsage, err)
	}
	token := os.Getenv("FOREMAN_AGENT_TOKEN")
	if *tokenFile != "" {
		b, err := os.ReadFile(*tokenFile)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(b))
	}
	if *server == "" || token == "" {
		return fmt.Errorf("%w: set -server and the agent token", cli.ErrUsage)
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	log, _, err := logger.New(stderr, logger.Config{Level: *level, Format: *format})
	if err != nil {
		return err
	}
	docker, host, err := sandbox.Open(ctx, *name, log)
	if err != nil {
		return fmt.Errorf("connect to Docker: %w", err)
	}
	defer func() { _ = docker.Close() }()
	log.Info("foreman-agent is starting", "server", *server, "docker", host.DockerEngine, "cpu_millis", host.CPUMillis, "memory_mb", host.MemoryMB)
	a := &agent.Agent{
		Server: &agentapi.Client{Base: *server, Token: token, HTTP: &http.Client{Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 15 * time.Minute, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
		}}},
		Docker: docker, Host: host, Version: buildinfo.Read("foreman-agent", version, commit, date).Version, Log: log, TmpDir: *tmp,
	}
	return a.Run(ctx)
}
