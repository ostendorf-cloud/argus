package store

import (
	"context"
	"testing"
	"time"
)

func TestPingAndOverviewOnAnEmptyDatabase(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if err := db.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if db.PoolStat().MaxConns() < 1 {
		t.Error("pool stats are empty")
	}
	o, err := db.Overview(ctx, 90*time.Second)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if len(o.OpenItems) != 0 || o.Queue != 0 || o.DevicesOnline != 0 || o.DevicesTotal != 0 || len(o.Runs) != 0 {
		t.Errorf("an empty database has counts: %+v", o)
	}
}
