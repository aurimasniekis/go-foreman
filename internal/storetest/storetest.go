// Package storetest opens migrated databases for tests.
package storetest

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/aurimasniekis/go-x/keyring"
	"github.com/aurimasniekis/go-x/sqlitedb"
	"github.com/aurimasniekis/go-x/sqlitedb/sqlitetest"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

//nolint:gochecknoglobals // one key for all test databases, so the template's keys open
var kek = keyring.GenerateKEK()

func wrapper() keyring.KeyWrapper {
	w, err := keyring.NewLocalWrapper(kek)
	if err != nil {
		panic(err)
	}
	return w
}

//nolint:gochecknoglobals // migrations run once per test binary
var template = sqlitetest.NewTemplate(func(ctx context.Context, db *sqlitedb.DB) error {
	_, err := store.New(ctx, db, wrapper(), slog.New(slog.DiscardHandler))
	return err
})

// txMax is how long a write transaction may hold the write lock before its
// test fails, when SQLITETEST_TX_MAX is unset. SQLite has one writer, so a
// transaction that waits for anything but the database (the network, a
// subprocess, a timer) blocks every other write. The hold is wall-clock time
// and includes the disk and the scheduler: on a busy machine one insert can
// take several hundred milliseconds, so go-x's 100 ms default fails at random
// here. This bound catches only a gross stall, locally and in the docker job.
//
// When SQLITETEST_TX_MAX is set, go-x uses that value instead (multiplied by
// its race factor under -race). CI's go job sets 100 ms to hold its unit tests
// to the strict limit. An explicit TxMax ignores the variable, so the option is
// passed only when the variable is unset.
const txMax = 2 * time.Second

// Open returns an empty, migrated store that is closed with the test.
func Open(tb testing.TB) *store.Store {
	tb.Helper()
	var opts []sqlitetest.Option
	if _, set := os.LookupEnv(sqlitetest.EnvTxMax); !set {
		opts = append(opts, sqlitetest.TxMax(txMax))
	}
	db := template.Open(tb, opts...)
	s, err := store.New(tb.Context(), db, wrapper(), slog.New(slog.DiscardHandler))
	if err != nil {
		tb.Fatal(err)
	}
	return s
}
