// Command getclaude downloads one release of Claude Code and checks it
// against the checksum in its release manifest. Image builds use it.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/aurimasniekis/go-x/claude/dist"
)

func main() {
	version := flag.String("version", "", "exact version")
	platform := flag.String("platform", "", "such as linux-x64; default: this machine")
	out := flag.String("out", "claude", "where to write the program")
	flag.Parse()
	if err := get(context.Background(), dist.Version(*version), *platform, *out); err != nil {
		log.Fatal(err)
	}
}

func get(ctx context.Context, version dist.Version, platform, out string) (err error) {
	cache, err := os.MkdirTemp("", "claude-")
	if err != nil {
		return err
	}
	opts := []dist.Option{}
	if platform != "" {
		opts = append(opts, dist.WithPlatform(platform))
	}
	m, err := dist.New(filepath.Join(cache, "dist"), opts...)
	if err != nil {
		return err
	}
	defer m.Close()
	got, err := m.Ensure(ctx, version)
	if err != nil {
		return err
	}
	src, err := os.Open(got.Path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755) //nolint:gosec // a program
	if err != nil {
		return err
	}
	if _, err = io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	fmt.Printf("Claude Code %s %s, sha256 %s\n", got.Version, got.Platform, got.SHA256)
	return dst.Close()
}
