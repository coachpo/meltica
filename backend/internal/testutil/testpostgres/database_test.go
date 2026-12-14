package testpostgres_test

import (
	"os"
	"testing"

	"github.com/coachpo/meltica/internal/testutil/testpostgres"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

func TestParallelFixturesAreMigratedAndIndependent(t *testing.T) {
	for _, name := range []string{"a", "b", "c", "d"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := testpostgres.New(t)
			var version int
			var dirty bool
			if err := db.QueryRow(t.Context(), "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil || version < 1 || dirty {
				t.Fatal("missing or dirty migration state", version, dirty, err)
			}
			// The alias is unique in each database. A shared writable fixture
			// would fail even if all the subtests happened to run in series.
			if _, err := db.Exec(t.Context(), `INSERT INTO providers (alias,display_name,adapter_identifier)
    VALUES ('isolated','Local fixture',$1)`, name); err != nil {
				t.Fatal(err)
			}
			var actual string
			if err := db.QueryRow(t.Context(), "SELECT adapter_identifier FROM providers WHERE alias='isolated'").Scan(&actual); err != nil || actual != name {
				t.Fatal("fixture write crossed databases", actual, err)
			}
		})
	}
}

func TestWorkerClonesHaveIndependentLifetimes(t *testing.T) {
	first := testpostgres.New(t)
	var other string
	t.Run("next gateway", func(t *testing.T) {
		second := testpostgres.New(t)
		if err := second.QueryRow(t.Context(), "SELECT current_database()").Scan(&other); err != nil {
			t.Fatal(err)
		}
		if _, err := second.Exec(t.Context(), "INSERT INTO providers (alias,display_name,adapter_identifier) VALUES ('only-here','test','local')"); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := first.QueryRow(t.Context(), "SELECT count(*) FROM providers WHERE alias='only-here'").Scan(&count); err != nil || count != 0 {
			t.Fatal("gateway data crossed databases", count, err)
		}
	})
	var released bool
	if err := first.QueryRow(t.Context(), "SELECT NOT EXISTS (SELECT 1 FROM pg_database WHERE datname=$1)", other).Scan(&released); err != nil || !released {
		t.Fatal("gateway database not released", err)
	}
}
