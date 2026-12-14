package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"strings"
	"testing"

	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMigrationCLIValidatesBeforeConnecting(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if err := run([]string{"up"}, io.Discard); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("missing destination: %v", err)
	}
	t.Setenv("DATABASE_URL", "postgres://user:never-print-me@127.0.0.1:1/test")
	if err := run([]string{"-database", "", "down", "0"}, io.Discard); err == nil || !strings.Contains(err.Error(), "-database cannot be empty") {
		t.Fatalf("explicit empty target fell back to environment: %v", err)
	}
	var help bytes.Buffer
	if err := run([]string{"-help"}, &help); !errors.Is(err, flag.ErrHelp) || strings.Contains(help.String(), "never-print-me") {
		t.Error("help must not include the connection string")
	}
	for _, tc := range []struct {
		args string
		want string
	}{
		{"", "command required"}, {"other", "unknown command"}, {"-timeout=0s up", "timeout"},
		{"up down", "usage"}, {"down 2 more", "usage"}, {"down no", "invalid down steps"}, {"down 0", "positive"}, {"down -2", "positive"},
	} {
		err := run(strings.Fields(tc.args), io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want %q, got %v", tc.args, tc.want, err)
		}
	}
}

func TestMigrationCLIRoundTrip(t *testing.T) {
	db := testpostgres.New(t)
	t.Setenv("DATABASE_URL", db.Config().ConnString())
	for _, step := range []struct {
		args    string
		version int
	}{
		{"up", 17}, {"down", 16}, {"-quiet -path ../../db/migrations up", 17}, {"down 17", 0}, {"up", 17},
	} {
		var log bytes.Buffer
		if err := run(strings.Fields(step.args), &log); err != nil {
			t.Fatalf("%s: %v", step.args, err)
		}
		if strings.Contains(step.args, "-quiet") && log.Len() != 0 {
			t.Fatal("quiet ignored")
		}
		var version int
		if err := db.QueryRow(t.Context(), "SELECT COALESCE(max(version),0) FROM schema_migrations WHERE NOT dirty").Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != step.version {
			t.Fatalf("%s got version %d", step.args, version)
		}
	}
}
