// Package testpostgres provisions an isolated, migrated database per test.
package testpostgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/docker/go-connections/nat"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // register pgx for the SQL readiness probe
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/coachpo/meltica/internal/infra/persistence/migrations"
)

// Multi-case suites share the server and an untouched migrated template.
// Pools, schemas, rows and migration state are private to each test. Start
// lazily so selecting a pure unit test does not require the Docker daemon.
type cluster struct {
	once      sync.Once
	container *testcontainers.DockerContainer
	endpoint  string
	password  uuid.UUID
	err       error
}

var suite *cluster

// Run is a TestMain entry point. Startup errors fail the calling test and
// cleanup errors fail the suite. Never skip tests when Docker is unavailable.
func Run(m *testing.M) int {
	suite = new(cluster)
	code := m.Run()
	if err := testcontainers.TerminateContainer(suite.container); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

func dsn(endpoint string, password uuid.UUID, name string) string {
	u := new(url.URL)
	u.Scheme, u.Host, u.Path = "postgres", endpoint, "/"+name
	u.User = url.UserPassword("postgres", password.String())
	u.RawQuery = "sslmode=disable"
	return u.String()
}

func (c *cluster) start(ctx context.Context, password uuid.UUID) {
	c.password = password
	const port = "5432/tcp"
	ctr, err := testcontainers.Run(ctx, "postgres:16-alpine",
		testcontainers.WithEnv(map[string]string{"POSTGRES_PASSWORD": c.password.String(), "POSTGRES_DB": "meltica"}),
		testcontainers.WithExposedPorts(port),
		testcontainers.WithWaitStrategy(wait.ForSQL(port, "pgx", func(host string, mapped nat.Port) string {
			return dsn(net.JoinHostPort(host, mapped.Port()), c.password, "meltica")
		})),
	)
	c.container = ctr
	if err != nil {
		c.err = fmt.Errorf("start PostgreSQL: %w", err)
		return
	}
	addr, err := ctr.PortEndpoint(ctx, port, "")
	if err != nil {
		c.err = fmt.Errorf("PostgreSQL endpoint: %w", err)
		return
	}
	c.endpoint = addr
	if err := migrations.Apply(ctx, dsn(addr, c.password, "meltica"), "", nil); err != nil {
		c.err = fmt.Errorf("apply embedded migrations: %w", err)
	}
}

// WithTemplate keeps a disposable PostgreSQL server alive while a browser
// worker runs separate gateway processes. Only its mapped address is reported.
func WithTemplate(ctx context.Context, password uuid.UUID, run func(string) error) (err error) {
	c := new(cluster)
	defer func() {
		err = errors.Join(err, testcontainers.TerminateContainer(c.container))
	}()
	c.start(ctx, password)
	if c.err != nil {
		return c.err
	}
	return run(c.endpoint)
}

// New returns an isolated database at the gateway's embedded migration
// head. Standalone tests own their container; suites clone the initial DB.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	c := suite
	if c == nil {
		c = new(cluster)
		c.start(ctx, uuid.New())
		testcontainers.CleanupContainer(t, c.container)
	} else {
		c.once.Do(func() { c.start(ctx, uuid.New()) })
	}
	if c.err != nil {
		t.Fatal(c.err)
	}
	if suite != nil {
		return Clone(t, c.endpoint, c.password)
	}
	return open(t, dsn(c.endpoint, c.password, "meltica"))
}

// Clone opens a fresh database on a server owned by Run or WithTemplate.
// Never connect to the migrated template during CREATE DATABASE.
func Clone(t testing.TB, endpoint string, password uuid.UUID) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	if host, port, err := net.SplitHostPort(endpoint); err != nil || host == "" || port == "" || password == uuid.Nil {
		t.Fatal("missing test database endpoint or worker key")
	}
	admin, err := pgx.Connect(ctx, dsn(endpoint, password, "postgres"))
	if err != nil {
		t.Fatalf("connect PostgreSQL: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.WithoutCancel(ctx)) })
	name := "test_" + uuid.NewString()
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+identifier+" TEMPLATE meltica"); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	// The pool is closed first. A long-lived worker must not accumulate a
	// database per completed case, or silently evict a leaking connection.
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+identifier); err != nil {
			t.Errorf("release test database: %v", err)
		}
	})
	return open(t, dsn(endpoint, password, name))
}

func open(t testing.TB, target string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), target)
	if err != nil {
		t.Fatalf("create PostgreSQL pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
