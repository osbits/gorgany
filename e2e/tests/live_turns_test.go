//go:build livedb

package e2e

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/osbits/gorgany/v2/app/core"
)

// db:migrate and db:seed run in processes of their own here, as two deploys are.

const turnsChildEnv = "GORGANY_E2E_TURNS_CHILD"

type turnPrice struct {
	Id     int
	Amount int
}

func (turnPrice) TableName() string { return "turn_prices" }

// inCents changes data and then the schema: MySQL commits the first with the second.
type inCents struct{ takes time.Duration }

func (inCents) Name() string { return "turn_amounts_in_cents" }
func (m inCents) Up() core.MigrationClosure {
	return func(g *gorm.DB) error {
		fmt.Println("MIGRATING")
		if err := g.Exec("UPDATE turn_prices SET amount = amount * 100").Error; err != nil {
			return err
		}
		time.Sleep(m.takes)
		return g.Exec("CREATE TABLE turn_log (id INT)").Error
	}
}
func (inCents) Down() core.MigrationClosure {
	return func(g *gorm.DB) error { return g.Exec("DROP TABLE turn_log").Error }
}

type turnSeeder struct{}

func (turnSeeder) Name() string { return "turn_seeder" }
func (turnSeeder) CollectInsertModels() []any {
	time.Sleep(200 * time.Millisecond)
	return []any{&turnPrice{Amount: 7}}
}

// tables is a migration for some tables, and slowTable one that takes its time.
func tables(names ...string) core.IMigration { return tablesMigration(names) }

type tablesMigration []string

func (m tablesMigration) Name() string { return m[0] }
func (m tablesMigration) Up() core.MigrationClosure {
	return func(g *gorm.DB) error {
		for _, name := range m {
			if err := g.Exec("CREATE TABLE " + name + " (id INT)").Error; err != nil {
				return err
			}
		}
		return nil
	}
}
func (m tablesMigration) Down() core.MigrationClosure {
	return func(g *gorm.DB) error {
		for _, name := range m {
			if err := g.Exec("DROP TABLE " + name).Error; err != nil {
				return err
			}
		}
		return nil
	}
}

type slowTable struct{ name string }

func (m slowTable) Name() string { return m.name }
func (m slowTable) Up() core.MigrationClosure {
	return func(g *gorm.DB) error {
		fmt.Println("MIGRATING")
		time.Sleep(2 * time.Second)
		return tables(m.name).Up()(g)
	}
}
func (m slowTable) Down() core.MigrationClosure { return tables(m.name).Down() }

// ownWays is a migration that also works past its transaction, which a lock in that transaction or on
// its connection was in the way of.
type ownWays struct{ engine string }

func (ownWays) Name() string { return "turn_own_ways" }
func (m ownWays) Up() core.MigrationClosure {
	return func(tx *gorm.DB) error {
		pool, err := tx.DB()
		if err != nil {
			return err
		}
		outside := map[string]string{
			// waits for every transaction that has a snapshot
			"postgres": "CREATE INDEX CONCURRENTLY turn_index ON turn_prices (amount)",
			// is an error in a transaction whose snapshot is older
			"mysql":     "ALTER TABLE turn_prices ADD COLUMN note INT",
			"sqlserver": "ALTER TABLE turn_prices ADD note INT",
		}[m.engine]
		if m.engine == "postgres" { // has to come first
			if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL SERIALIZABLE").Error; err != nil {
				return err
			}
		}
		if _, err := pool.Exec(outside); err != nil {
			return err
		}
		return tx.Exec("UPDATE turn_prices SET amount = amount + 1").Error
	}
}
func (ownWays) Down() core.MigrationClosure { return nil }

// aloneInDatabase is a migration that SQL Server lets through only while nobody else is connected to the
// database.
type aloneInDatabase struct{}

func (aloneInDatabase) Name() string { return "turn_snapshot" }
func (aloneInDatabase) Up() core.MigrationClosure {
	return func(g *gorm.DB) error {
		return g.Exec("COMMIT; ALTER DATABASE CURRENT SET READ_COMMITTED_SNAPSHOT ON; BEGIN TRANSACTION").Error
	}
}
func (aloneInDatabase) Down() core.MigrationClosure { return nil }

const turnsDatabase = "gorgany_turns"

func turnsScenario(command, engine string) string { return command + "/" + engine }

// TestTurnsChildProcess is the child of the tests below. In any other run it returns at once.
func TestTurnsChildProcess(t *testing.T) {
	command, engine, isChild := strings.Cut(os.Getenv(turnsChildEnv), "/")
	if !isChild {
		return
	}
	viper.Set("databases", map[string]any{"default": map[string]func() map[string]any{
		"postgres": pgConfig, "mysql": mysqlConfig, "sqlserver": mssqlConfig,
	}[engine]()})

	switch command {
	case "migrate":
		runMigrateUp(t, "default", inCents{takes: 300 * time.Millisecond}, scopedMigration{name: "turn_second", table: "turn_second"})
	case "slow":
		runMigrateUp(t, "default", tables("turn_first", "turn_second"), slowTable{"turn_log"})
	case "down":
		runMigrateDown(t, "default", 1, tables("turn_first", "turn_second"), slowTable{"turn_log"})
	case "hang":
		runMigrateUp(t, "default", inCents{takes: time.Minute})
	case "alone":
		config := mssqlConfig()
		config["db"] = turnsDatabase
		viper.Set("databases", map[string]any{"default": config})
		runMigrateUp(t, "default", slowTable{"turn_log"}, aloneInDatabase{})
	case "own-ways":
		runMigrateUp(t, "default", ownWays{engine})
	case "seed":
		runSeed(t, "default", turnSeeder{})
	}
}

func dropTurnTables(t *testing.T, g *gorm.DB) {
	t.Helper()
	for _, table := range []string{"turn_prices", "turn_log", "turn_first", "turn_second", "migrations", "seeders"} {
		require.NoError(t, g.Migrator().DropTable(table))
	}
}

func prepareTurns(t *testing.T, g *gorm.DB) {
	t.Helper()
	dropTurnTables(t, g)
	t.Cleanup(func() { dropTurnTables(t, g) })
	require.NoError(t, g.AutoMigrate(&turnPrice{}))
	require.NoError(t, g.Create(&turnPrice{Amount: 5}).Error)
}

func amounts(t *testing.T, g *gorm.DB) (amounts []int) {
	t.Helper()
	require.NoError(t, g.Model(&turnPrice{}).Order("id").Pluck("amount", &amounts).Error)
	return amounts
}

// TestParallelDeploysMigrateAndSeedOnce, in a database that has no table for the records either. Every
// run succeeds. On MySQL both used to change the amounts, and on the others one failed.
func TestParallelDeploysMigrateAndSeedOnce(t *testing.T) {
	everyEngine(t, func(t *testing.T, engine string, g *gorm.DB) {
		prepareTurns(t, g)
		for _, command := range []string{"migrate", "seed"} {
			var deploys sync.WaitGroup
			for range 4 {
				deploys.Add(1)
				go func() {
					defer deploys.Done()
					status, output := runScenarioInChild(t, "TestTurnsChildProcess", turnsChildEnv, turnsScenario(command, engine))
					assert.Zero(t, status, output)
				}()
			}
			deploys.Wait()
		}

		assert.Equal(t, []int{500, 7}, amounts(t, g))
		for table, want := range map[string]int64{"migrations": 2, "seeders": 1} {
			var count int64
			require.NoError(t, g.Table(table).Count(&count).Error)
			assert.Equal(t, want, count, table)
		}
	})
}

// TestAMigrationRunsAsIfThereWereNoLock
func TestAMigrationRunsAsIfThereWereNoLock(t *testing.T) {
	everyEngine(t, func(t *testing.T, engine string, g *gorm.DB) {
		prepareTurns(t, g)
		status, output := runScenarioInChild(t, "TestTurnsChildProcess", turnsChildEnv, turnsScenario("own-ways", engine))
		assert.Zero(t, status, output)
		assert.Equal(t, []int{6}, amounts(t, g))
	})
}

// TestAWaitingRunIsNotInTheWay of an ALTER DATABASE that waits until nobody else is connected.
func TestAWaitingRunIsNotInTheWay(t *testing.T) {
	g := gormOf(t, mssqlDataSource(t, mssqlConfig()))
	drop := func() {
		require.NoError(t, g.Exec("IF DB_ID('"+turnsDatabase+"') IS NOT NULL BEGIN "+
			"ALTER DATABASE "+turnsDatabase+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; "+
			"DROP DATABASE "+turnsDatabase+" END").Error)
	}
	drop()
	t.Cleanup(drop)
	require.NoError(t, g.Exec("CREATE DATABASE "+turnsDatabase).Error)

	started := time.Now()
	first := childOf("alone", "sqlserver")
	output, err := first.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, first.Start())
	waitUntilMigrating(t, output)
	status, said := runScenarioInChild(t, "TestTurnsChildProcess", turnsChildEnv, turnsScenario("alone", "sqlserver"))
	rest, _ := io.ReadAll(output)
	assert.NoError(t, first.Wait(), string(rest))
	assert.Zero(t, status, said)
	assert.Contains(t, said, "Waiting for our turn")
	assert.Less(t, time.Since(started), time.Minute)
}

// TestARollbackThatWaitedRollsBackNothingElse: what it was asked for is no longer the last migration.
func TestARollbackThatWaitedRollsBackNothingElse(t *testing.T) {
	everyEngine(t, func(t *testing.T, engine string, g *gorm.DB) {
		prepareTurns(t, g)
		slow := childOf("slow", engine)
		output, err := slow.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, slow.Start())
		waitUntilMigrating(t, output)

		status, said := runScenarioInChild(t, "TestTurnsChildProcess", turnsChildEnv, turnsScenario("down", engine))
		_, _ = io.Copy(io.Discard, output)
		require.NoError(t, slow.Wait())

		assert.Equal(t, 1, status, said)
		assert.Contains(t, said, "Nothing was rolled back")
		var names []string
		require.NoError(t, g.Table("migrations").Order("name").Pluck("name", &names).Error)
		assert.Equal(t, []string{"turn_first", "turn_log"}, names)
	})
}

func childOf(command, engine string) *exec.Cmd {
	child := exec.Command(os.Args[0], "-test.run=^TestTurnsChildProcess$", "-test.count=1", "-test.timeout=2m")
	child.Env = append(os.Environ(), turnsChildEnv+"="+turnsScenario(command, engine),
		requireLiveEnvVar+"=", requireSQLServerEnvVar+"=")
	return child
}

func waitUntilMigrating(t *testing.T, output io.Reader) {
	t.Helper()
	seen := ""
	for buffer := make([]byte, 1024); !strings.Contains(seen, "MIGRATING"); {
		n, err := output.Read(buffer)
		require.NoError(t, err, seen)
		seen += string(buffer[:n])
	}
}

// TestADeployThatDiesEndsItsTurn: the next one does not wait for a lock nobody holds any more.
func TestADeployThatDiesEndsItsTurn(t *testing.T) {
	everyEngine(t, func(t *testing.T, engine string, g *gorm.DB) {
		prepareTurns(t, g)

		dying := childOf("hang", engine)
		output, err := dying.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, dying.Start())
		waitUntilMigrating(t, output)
		time.Sleep(200 * time.Millisecond) // into the pause after the UPDATE
		require.NoError(t, dying.Process.Kill())
		_ = dying.Wait()

		started := time.Now()
		status, said := runScenarioInChild(t, "TestTurnsChildProcess", turnsChildEnv, turnsScenario("migrate", engine))
		assert.Zero(t, status, said)
		assert.Less(t, time.Since(started), 30*time.Second)
		assert.Equal(t, []int{500}, amounts(t, g), "nothing of the run that died was committed")
	})
}
