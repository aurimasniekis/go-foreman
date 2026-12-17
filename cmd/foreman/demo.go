package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"

	"github.com/aurimasniekis/go-foreman/internal/config"
	"github.com/aurimasniekis/go-foreman/internal/demo"
)

// demoServe is serve with defaults for trying Foreman out: its own data
// directory, a known administrator password and example data.
func demoServe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	dir, listen := ".data/demo", "127.0.0.1:8484"
	// The flags given win over these defaults, as the last one counts.
	defaults := []string{"-data.dir=" + dir, "-http.listen=" + listen, "-log.format=text"}
	pw := os.Getenv(config.EnvPrefix + "_BOOTSTRAP_PASSWORD")
	if pw == "" {
		pw = demo.Password
		if err := os.Setenv(config.EnvPrefix+"_BOOTSTRAP_PASSWORD", pw); err != nil {
			return err
		}
	}
	more := func(fs *flag.FlagSet) { fs.Bool("reset", false, "delete the demo data directory first") }
	// The directory must be known before opening, to reset it.
	probe := flag.NewFlagSet("", flag.ContinueOnError)
	probe.SetOutput(io.Discard)
	d := probe.String("data.dir", dir, "")
	r := probe.Bool("reset", false, "")
	addr := probe.String("http.listen", listen, "")
	_ = probe.Parse(args)
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("%s is taken; choose another address with -http.listen=127.0.0.1:PORT (make demo DEMO_ARGS=-http.listen=127.0.0.1:PORT): %w", *addr, err)
	}
	_ = l.Close()
	if *r {
		if filepath.Clean(*d) == "." || filepath.Clean(*d) == "/" {
			return fmt.Errorf("refusing to delete %q", *d)
		}
		if err := os.RemoveAll(*d); err != nil {
			return err
		}
	}
	a, err := open(ctx, "demo", append(defaults, args...), stderr, more)
	if err != nil {
		return ignoreHelp(err)
	}
	seeded, err := demo.Seed(ctx, a)
	if err != nil {
		return errors.Join(err, a.Close())
	}
	fmt.Fprintf(stdout, "\nForeman demo at %s\n\n", a.URL())
	fmt.Fprintf(stdout, "  Sign in as admin, or %s, %s or %s; every password is %s\n", demo.Users[0].Username, demo.Users[1].Username, demo.Users[2].Username, pw)
	if seeded {
		fmt.Fprintf(stdout, "  Example data was added to %s\n", *d)
	} else {
		fmt.Fprintf(stdout, "  Data from earlier in %s; start over with -reset\n", *d)
	}
	fmt.Fprintln(stdout, "\nStop with Ctrl-C.")
	return errors.Join(a.Run(ctx), a.Close())
}
