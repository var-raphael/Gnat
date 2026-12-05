package config

import (
	"strings"
	"testing"
)

func setBase(t *testing.T) {
	t.Setenv("GNAT_API_KEY", "k")
	t.Setenv("GNAT_DASHBOARD_PASSWORD", "p")
	t.Setenv("GNAT_SITES", "example.com")
	t.Setenv("GNAT_DB_DRIVER", "")
	t.Setenv("GNAT_DB_URL", "")
	t.Setenv("GNAT_DB_HOST", "")
	t.Setenv("GNAT_DB_USER", "")
	t.Setenv("GNAT_DB_NAME", "")
}

func TestDBURL(t *testing.T) {
	cases := []struct {
		name, url, driver string
		wantErr           string
	}{
		{"postgres scheme", "postgres://user:s3cr3t@host/db?sslmode=require", "", ""},
		{"postgresql scheme", "postgresql://user:s3cr3t@host:5432/db", "", ""},
		{"wrong scheme", "mysql://user:s3cr3t@host/db", "", "postgres:// or postgresql://"},
		{"no host", "postgres:///db", "", "missing a host"},
		{"no database", "postgres://user:s3cr3t@host", "", "missing a database name"},
		{"bad escape", "postgres://user:s3cr3t%zz@host/db", "", "percent-encoded"},
		{"mysql driver", "postgres://user:s3cr3t@host/db", "mysql", "only supports postgres"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setBase(t)
			t.Setenv("GNAT_DB_URL", c.url)
			t.Setenv("GNAT_DB_DRIVER", c.driver)
			cfg, err := Load()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if cfg.Database.Driver != "postgres" || cfg.Database.URL != c.url {
					t.Fatalf("got driver %q url %q", cfg.Database.Driver, cfg.Database.URL)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want error containing %q, got %v", c.wantErr, err)
			}
			if strings.Contains(err.Error(), "s3cr3t") {
				t.Fatalf("error leaks the password: %v", err)
			}
		})
	}
}

func TestSqliteDefaultUnchanged(t *testing.T) {
	setBase(t)
	cfg, err := Load()
	if err != nil || cfg.Database.Driver != "sqlite" {
		t.Fatalf("got %v %v", cfg, err)
	}
}

func TestMaxConns(t *testing.T) {
	setBase(t)
	t.Setenv("GNAT_DB_MAX_CONNS", "20")
	cfg, err := Load()
	if err != nil || cfg.Database.MaxConns != 20 {
		t.Fatalf("got %v %v", cfg, err)
	}

	t.Setenv("GNAT_DB_MAX_CONNS", "-1")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "GNAT_DB_MAX_CONNS") {
		t.Fatalf("want error for negative value, got %v", err)
	}

	t.Setenv("GNAT_DB_MAX_CONNS", "")
	cfg, err = Load()
	if err != nil || cfg.Database.MaxConns != 0 {
		t.Fatalf("default should be 0, got %v %v", cfg, err)
	}
}
