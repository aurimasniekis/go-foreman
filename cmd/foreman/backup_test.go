package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/apptest"
	"github.com/aurimasniekis/go-foreman/internal/config"
)

// A backup taken while the server runs restores into a working server.
func TestBackupRestores(t *testing.T) {
	live := apptest.New(t)
	dir := live.Config().Data.Dir
	admin := live.Admin()
	admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "kept", "roles": []string{"viewer"}, "password": "a-long-password-1"}, nil)

	out := filepath.Join(t.TempDir(), "copy.db")
	var stdout, stderr bytes.Buffer
	if err := backup(t.Context(), []string{"-data.dir", dir, "-o", out}, &stdout, &stderr); err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != out {
		t.Fatalf("printed %q", stdout.String())
	}
	// Writing over an existing file is refused.
	if err := backup(t.Context(), []string{"-data.dir", dir, "-o", out}, &stdout, &stderr); err == nil {
		t.Fatal("overwrote a file")
	}

	// Restore: the copy and the master key in a new data directory.
	restored := t.TempDir()
	for from, to := range map[string]string{out: "foreman.db", filepath.Join(dir, "master.key"): "master.key"} {
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(restored, to), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	back := apptest.New(t, func(c *config.Config) { c.Data.Dir = restored })
	back.SignIn("kept", "a-long-password-1")
}

func TestBackupWithoutDatabase(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := backup(t.Context(), []string{"-data.dir", t.TempDir()}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "there is no database") {
		t.Fatalf("%v", err)
	}
}
