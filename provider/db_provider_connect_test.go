package provider

import (
	"sync"
	"testing"
	"time"

	dsconfig "github.com/osbits/gorgany/v2/db/sql/config"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"github.com/osbits/gorgany/v2/db/sql/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A datasource keeps trying to make its first connection for the budget its `connect` block
// sets, and warns for each attempt by the name the config gives it. Both reach the driver
// through this provider, which is the only place the name is known.

var (
	recordedMu      sync.Mutex
	recordedConfigs = map[string]dsconfig.DataSource{}
)

// registerRecordingDriver installs a driver that keeps the config it was handed, by database.
func registerRecordingDriver(t *testing.T) {
	t.Helper()

	if _, already := driver.Lookup("recording_gorm"); already {
		return
	}
	driver.Register("recording_gorm", func(cfg dsconfig.DataSource) (dbCore.IDataSource, error) {
		recordedMu.Lock()
		defer recordedMu.Unlock()
		recordedConfigs[cfg.Database] = cfg
		return &stubDataSource{name: cfg.Database}, nil
	})
}

func recorded(t *testing.T, database string) dsconfig.DataSource {
	t.Helper()
	recordedMu.Lock()
	defer recordedMu.Unlock()
	cfg, ok := recordedConfigs[database]
	require.Truef(t, ok, "no datasource was built for %q", database)
	return cfg
}

// TestTheDriverIsToldTheDatasourcesNameAndItsConnectBlock.
func TestTheDriverIsToldTheDatasourcesNameAndItsConnectBlock(t *testing.T) {
	registerRecordingDriver(t)

	patient := stubDbConfig("patient_db")
	patient["driver"] = "recording_gorm"
	patient["connect"] = map[string]any{"retry_for": "90s", "attempt_timeout": "3s"}

	once := stubDbConfig("once_db")
	once["driver"] = "recording_gorm"
	once["connect"] = map[string]any{"retry_for": 0}

	unset := stubDbConfig("unset_db")
	unset["driver"] = "recording_gorm"

	withDatabasesConfig(t, map[string]any{"default": unset, "reports": patient, "legacy": once})
	bootDbProvider(t)

	reports := recorded(t, "patient_db")
	assert.Equal(t, "reports", reports.Name, "the name is the key the block sits under")
	assert.Equal(t, 90*time.Second, reports.Connect.Budget())
	assert.Equal(t, 3*time.Second, reports.Connect.AttemptTimeout)

	legacy := recorded(t, "once_db")
	assert.Equal(t, "legacy", legacy.Name)
	assert.Zero(t, legacy.Connect.Budget(), "retry_for: 0 is one attempt")

	def := recorded(t, "unset_db")
	assert.Equal(t, "default", def.Name)
	assert.Equal(t, dsconfig.DefaultConnectRetryFor, def.Connect.Budget(), "no connect block retries for the default")
}
