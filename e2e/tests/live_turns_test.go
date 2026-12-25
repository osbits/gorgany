//go:build livedb

package e2e

import (
	"fmt"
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
	case "hang":
		runMigrateUp(t, "default", inCents{takes: time.Minute})
	case "seed":
		runSeed(t, "default", turnSeeder{})
	}
}

func dropTurnTables(t *testing.T, g *gorm.DB) {
	t.Helper()
	for _, table := range []string{"turn_prices", "turn_log", "turn_second", "migrations", "seeders"} {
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

// TestADeployThatDiesEndsItsTurn: the next one does not wait for a lock nobody holds any more.
func TestADeployThatDiesEndsItsTurn(t *testing.T) {
	everyEngine(t, func(t *testing.T, engine string, g *gorm.DB) {
		prepareTurns(t, g)

		dying := exec.Command(os.Args[0], "-test.run=^TestTurnsChildProcess$", "-test.count=1", "-test.timeout=2m")
		dying.Env = append(os.Environ(), turnsChildEnv+"="+turnsScenario("hang", engine),
			requireLiveEnvVar+"=", requireSQLServerEnvVar+"=")
		output, err := dying.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, dying.Start())
		seen := ""
		for buffer := make([]byte, 1024); !strings.Contains(seen, "MIGRATING"); {
			n, err := output.Read(buffer)
			require.NoError(t, err, seen)
			seen += string(buffer[:n])
		}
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
