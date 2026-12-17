// Command foreman-runner is Foreman's part inside a run container. It is
// started as the container's command; nothing in it is meant to be used by
// hand.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/cli"
	"github.com/aurimasniekis/go-x/logger"

	"github.com/aurimasniekis/go-foreman/internal/claude"
	"github.com/aurimasniekis/go-foreman/internal/claudecode"
	"github.com/aurimasniekis/go-foreman/internal/runner"
	"github.com/aurimasniekis/go-foreman/internal/runtime"
)

//nolint:gochecknoglobals // set by the linker
var version, commit, date string

func main() {
	cli.Main(cli.Dispatch(
		cli.Command{Name: "run", Summary: "wait for a run and execute it", Run: run},
		cli.Command{Name: "connect", Summary: "join standard input and output with a socket of the runner", Run: connect},
		cli.Command{Name: claude.ChildCommand, Summary: "answer Claude Code's hooks", Run: func(ctx context.Context, args []string, _, _ io.Writer) error {
			return claude.Child(ctx, args)
		}},
		cli.VersionCommand(buildinfo.Read("foreman-runner", version, commit, date)),
	), cli.WithName("foreman-runner"))
}

func run(ctx context.Context, _ []string, _, stderr io.Writer) error {
	if os.Getuid() == 0 {
		return fmt.Errorf("refusing to run as root")
	}
	log, _, err := logger.New(stderr, logger.Config{Level: os.Getenv("FOREMAN_RUNNER_LOG_LEVEL")})
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	r := &runner.Runner{Dirs: runner.DefaultDirs(), Runtimes: []runtime.Runtime{&claude.Runtime{Log: log, Binary: os.Getenv(claudecode.EnvBinary)}}, Self: self, Log: log}
	return r.Serve(ctx)
}

func connect(_ context.Context, args []string, _, _ io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: connect takes the name of a socket", cli.ErrUsage)
	}
	return runner.Connect(runner.DefaultDirs().Private, args[0], os.Stdin, os.Stdout)
}
