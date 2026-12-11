package open

import (
	"testing"

	"conman-backend/internal/tsdb"
)

func TestClickHouseBackendNeedsClickHouseDSN(t *testing.T) {
	for _, dsn := range []string{"", "host=db user=x dbname=y", "postgres://u:p@h/db"} {
		_, err := Open(Settings{Backend: "clickhouse", DSN: dsn, Retention: tsdb.Retention{}}, nil, "sqlite")
		if err == nil {
			t.Errorf("DSN %q: want error for METRICS_BACKEND=clickhouse", dsn)
		}
	}
}

func TestUnknownBackendRejected(t *testing.T) {
	if _, err := Open(Settings{Backend: "mongo"}, nil, "sqlite"); err == nil {
		t.Fatal("want error for unknown METRICS_BACKEND")
	}
}

func TestIsClickHouseDSN(t *testing.T) {
	if !isClickHouseDSN("clickhouse://u:p@h:9000/db") || !isClickHouseDSN("clickhouses://u:p@h:9440/db") {
		t.Error("clickhouse schemes should be accepted")
	}
	if isClickHouseDSN("postgres://u:p@h/db") {
		t.Error("postgres DSN must not be accepted as ClickHouse")
	}
}
