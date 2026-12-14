// Package testpostgres provisions an isolated, migrated database per test.
package testpostgres

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"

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
	dsn       func(string) string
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

func (c *cluster) start(ctx context.Context) {
	password := uuid.NewString()
	const port = "5432/tcp"
	dsn := func(addr, name string) string {
		return fmt.Sprintf("postgres://postgres:%s@%s/%s?sslmode=disable", password, addr, name)
	}
	ctr, err := testcontainers.Run(ctx, "postgres:16-alpine",
		testcontainers.WithEnv(map[string]string{"POSTGRES_PASSWORD": password, "POSTGRES_DB": "meltica"}),
		testcontainers.WithExposedPorts(port),
		testcontainers.WithWaitStrategy(wait.ForSQL(port, "pgx", func(host string, mapped nat.Port) string {
			return dsn(net.JoinHostPort(host, mapped.Port()), "meltica")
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
	c.dsn = func(name string) string { return dsn(addr, name) }
	if err := migrations.Apply(ctx, c.dsn("meltica"), "", nil); err != nil {
		c.err = fmt.Errorf("apply embedded migrations: %w", err)
	}
}

// New returns an isolated database at the gateway's embedded migration
// head. Standalone tests own their container; suites clone the initial DB.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	c := suite
	if c == nil {
		c = new(cluster)
		c.start(ctx)
		testcontainers.CleanupContainer(t, c.container)
	} else {
		c.once.Do(func() { c.start(ctx) })
	}
	if c.err != nil {
		t.Fatal(c.err)
	}
	target := c.dsn("meltica")
	if suite != nil {
		// No client may connect to the template during CREATE DATABASE.
		admin, err := pgx.Connect(ctx, c.dsn("postgres"))
		if err != nil {
			t.Fatalf("connect PostgreSQL: %v", err)
		}
		defer func() { _ = admin.Close(context.WithoutCancel(ctx)) }()
		name := "test_" + uuid.NewString()
		if _, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE meltica"); err != nil {
			t.Fatalf("create test database: %v", err)
		}
		target = c.dsn(name)
	}
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatalf("create PostgreSQL pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
