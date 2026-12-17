package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/config"
)

func load(t *testing.T, yaml string) (config.Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "foreman.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := config.Load(path, false, nil)
	if err != nil {
		return config.Config{}, err
	}
	return l.Config, nil
}

func TestDefaults(t *testing.T) {
	c, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL() != "http://127.0.0.1:8080" || c.DatabasePath() != filepath.Join("data", "foreman.db") || c.Bootstrap.Username != "admin" {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestEnvironmentWinsOverFile(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("from a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_HTTP_EXTERNAL_URL", "https://foreman.example.com/")
	t.Setenv("FOREMAN_SECRETS_MASTER_KEY_FILE", key)
	c, err := load(t, "http:\n  external_url: http://localhost:1\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL() != "https://foreman.example.com" || c.Secrets.MasterKey.Value() != "from a file" {
		t.Errorf("got %q and %q", c.PublicURL(), c.Secrets.MasterKey.Value())
	}
}

func TestRefused(t *testing.T) {
	for name, yaml := range map[string]string{
		"unknown key":     "http:\n  port: 1\n",
		"URL with a path": "http:\n  external_url: https://example.com/foreman\n",
		"half of TLS":     "http:\n  tls_cert: a.pem\n",
		"inline secret":   "bootstrap:\n  password: hunter2\n",
	} {
		if _, err := load(t, yaml); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
