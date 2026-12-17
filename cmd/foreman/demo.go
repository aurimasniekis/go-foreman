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
	external := probe.String("http.external_url", os.Getenv(config.EnvPrefix+"_HTTP_EXTERNAL_URL"), "")
	_ = probe.Parse(args)
	// Sign-in only works from pages opened at the external URL, and
	// http://0.0.0.0 is nobody's: take the address of the default route.
	if host, port, err := net.SplitHostPort(*addr); err == nil && *external == "" {
		if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
			if own := outboundIP(); own != "" {
				defaults = append(defaults, "-http.external_url=http://"+net.JoinHostPort(own, port))
			}
		}
	}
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
	if err := demo.StartModel(ctx, a, a.Log()); err != nil {
		return errors.Join(err, a.Close())
	}
	local := *addr
	if host, port, err := net.SplitHostPort(local); err == nil && (host == "" || net.ParseIP(host).IsUnspecified()) {
		local = net.JoinHostPort("127.0.0.1", port)
	}
	agentNote := "  Runs execute here, in Docker, with the scripted demo model (not a real AI)"
	if err := demo.StartAgent(ctx, a, "http://"+local, a.Log()); err != nil {
		agentNote = "  Runs wait for an agent: " + err.Error()
	}
	fmt.Fprintf(stdout, "\nForeman demo at %s\n\n", a.URL())
	fmt.Fprintln(stdout, agentNote)
	fmt.Fprintf(stdout, "  Sign in as admin, or %s, %s or %s; every password is %s\n", demo.Users[0].Username, demo.Users[1].Username, demo.Users[2].Username, pw)
	if seeded {
		fmt.Fprintf(stdout, "  Example data was added to %s\n", *d)
	} else {
		fmt.Fprintf(stdout, "  Data from earlier in %s; start over with -reset\n", *d)
	}
	fmt.Fprintln(stdout, "\nStop with Ctrl-C.")
	return errors.Join(a.Run(ctx), a.Close())
}

// outboundIP is the address of the interface with the default route. Dialing
// UDP sends nothing.
func outboundIP() string {
	c, err := net.Dial("udp", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer func() { _ = c.Close() }()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.String()
	}
	return ""
}
