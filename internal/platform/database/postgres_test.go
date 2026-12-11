package database

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Pawstad/daymark-engine/config"
)

func TestBuildPoolConfig_DirectAndTransactionModes(t *testing.T) {
	base := config.DatabaseConfig{
		Host:            "localhost",
		Port:            5432,
		User:            "postgres",
		Password:        "secret",
		Name:            "daymark_dev",
		SSLMode:         "disable",
		PoolMode:        "direct",
		MaxConns:        12,
		MinConns:        3,
		MaxConnLifetime: time.Hour,
		MaxConnIdleTime: 30 * time.Minute,
	}

	t.Run("direct mode preserves default query exec mode", func(t *testing.T) {
		poolCfg, err := BuildPoolConfig(base)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if poolCfg.MaxConns != 12 || poolCfg.MinConns != 3 {
			t.Fatalf("unexpected pool bounds: max=%d min=%d", poolCfg.MaxConns, poolCfg.MinConns)
		}
		if poolCfg.ConnConfig.DefaultQueryExecMode == pgx.QueryExecModeSimpleProtocol {
			t.Fatal("did not expect simple protocol in direct pool mode")
		}
		if poolCfg.ConnConfig.ConnectTimeout != defaultConnectTimeout {
			t.Fatalf("expected connect timeout %v, got %v", defaultConnectTimeout, poolCfg.ConnConfig.ConnectTimeout)
		}
	})

	t.Run("transaction mode enables simple protocol for Supavisor", func(t *testing.T) {
		txCfg := base
		txCfg.PoolMode = "transaction"

		poolCfg, err := BuildPoolConfig(txCfg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if poolCfg.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeSimpleProtocol {
			t.Fatalf("expected QueryExecModeSimpleProtocol, got %v", poolCfg.ConnConfig.DefaultQueryExecMode)
		}
	})
}
