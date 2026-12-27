package config

import "testing"

func TestAnalyticsStoreSelection(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "", want: AnalyticsClickHouse},
		{raw: "clickhouse", want: AnalyticsClickHouse},
		{raw: " Postgres ", want: AnalyticsPostgres},
		{raw: "postgress", want: AnalyticsClickHouse, wantErr: true},
	}

	for _, tt := range tests {
		t.Setenv("ANALYTICS_STORE", tt.raw)

		if got := AnalyticsStore(); got != tt.want {
			t.Errorf("%q: AnalyticsStore() = %q, want %q", tt.raw, got, tt.want)
		}
		if err := CheckAnalyticsStore(); (err != nil) != tt.wantErr {
			t.Errorf("%q: CheckAnalyticsStore() error = %v, wantErr %v", tt.raw, err, tt.wantErr)
		}
	}
}

func TestAnalyticsEnabledFollowsTheSelectedStore(t *testing.T) {
	originalDB, originalCH := DB, CH
	t.Cleanup(func() { DB, CH = originalDB, originalCH })
	DB, CH = nil, nil

	t.Setenv("ANALYTICS_STORE", "postgres")
	if AnalyticsEnabled() {
		t.Error("Expected analytics off with no Postgres pool")
	}

	t.Setenv("ANALYTICS_STORE", "clickhouse")
	if AnalyticsEnabled() {
		t.Error("Expected analytics off with no ClickHouse connection")
	}
}
