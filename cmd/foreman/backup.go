package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/aurimasniekis/go-x/cli"
	"github.com/aurimasniekis/go-x/sqlitedb"
)

// backup writes a snapshot of the database with VACUUM INTO. It opens the
// file without the server's lock: SQLite lets a second process read while
// the server writes, and the copy holds every transaction committed before
// it started. Stored secrets stay encrypted in it; the master key is not
// copied, and the run files under the data directory are copied separately.
func backup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var out *string
	cfg, _, err := load("backup", args, stderr, func(fs *flag.FlagSet) {
		out = fs.String("o", "", "`file` to write; default backups/foreman-<time>.db in the data directory")
	})
	if err != nil {
		return ignoreHelp(err)
	}
	src := cfg.DatabasePath()
	if _, err := os.Stat(src); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: there is no database at %s; set -data.dir or -config", cli.ErrUsage, src)
		}
		return err
	}
	dst := *out
	if dst == "" {
		dst = filepath.Join(cfg.Data.Dir, "backups", "foreman-"+time.Now().UTC().Format("20060102T150405Z")+".db")
	}
	db, err := sqlitedb.Open(ctx, src, sqlitedb.WithReaders(1))
	if err != nil {
		return fmt.Errorf("open database %s: %w", src, err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Snapshot(ctx, dst); err != nil {
		return err
	}
	fmt.Fprintln(stdout, dst)
	return nil
}
