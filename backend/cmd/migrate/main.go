// Package main provides a CLI for executing database schema migrations.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coachpo/meltica/internal/infra/persistence/migrations"
)

const (
	defaultMigrationsPath = ""
	defaultTimeout        = 30 * time.Second
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(argv []string, out io.Writer) error {
	flags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	flags.SetOutput(out)
	var (
		dsn     = flags.String("database", "", "PostgreSQL DSN (prefer DATABASE_URL)")
		dir     = flags.String("path", defaultMigrationsPath, "Override migrations directory (defaults to embedded copy)")
		timeout = flags.Duration("timeout", defaultTimeout, "Maximum time to wait for database connectivity")
		quiet   = flags.Bool("quiet", false, "Suppress informational logs")
	)
	if err := flags.Parse(argv); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	specified := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "database" {
			specified = true
		}
	})
	if specified && strings.TrimSpace(*dsn) == "" {
		return errors.New("-database cannot be empty")
	}
	if !specified {
		*dsn = strings.TrimSpace(os.Getenv("DATABASE_URL"))
		if *dsn == "" {
			return errors.New("DATABASE_URL or -database is required")
		}
	}
	*dir = strings.TrimSpace(*dir)

	if *timeout <= 0 {
		return errors.New("timeout must be positive")
	}
	args := flags.Args()
	if len(args) == 0 {
		return errors.New("command required (up|down)")
	}

	var logger *log.Logger
	if !*quiet {
		logger = log.New(out, "meltica-migrate ", log.LstdFlags)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	switch args[0] {
	case "up":
		if len(args) != 1 {
			return errors.New("usage: up")
		}
		if err := migrations.Apply(ctx, *dsn, *dir, logger); err != nil {
			return fmt.Errorf("apply migrations: %w", err)
		}
	case "down":
		if len(args) > 2 {
			return errors.New("usage: down [positive steps]")
		}
		steps := 1
		if len(args) > 1 {
			n, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("invalid down steps %q: %w", args[1], err)
			}
			steps = n
		}
		if err := migrations.Rollback(ctx, *dsn, *dir, steps, logger); err != nil {
			return fmt.Errorf("rollback migrations: %w", err)
		}
	default:
		return fmt.Errorf("unknown command %q (expected up or down)", args[0])
	}

	return nil
}
