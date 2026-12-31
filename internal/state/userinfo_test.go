package state

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Resinat/Resin/internal/model"
)

func TestSubscriptionUserinfo_MigrationPersistenceAndRepair(t *testing.T) {
	dir := t.TempDir()
	engine, closer, err := PersistenceBootstrap(dir, dir)
	if err != nil {
		t.Fatalf("PersistenceBootstrap: %v", err)
	}
	defer closer.Close()

	// Create one valid subscription in state.db.
	sub := model.Subscription{
		ID:               "sub-1",
		Name:             "test",
		SourceType:       "remote",
		URL:              "https://example.com/sub",
		UpdateIntervalNs: int64(time.Minute),
		Enabled:          true,
		CreatedAtNs:      100,
		UpdatedAtNs:      100,
	}
	if err := engine.UpsertSubscription(sub); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}

	// Dirty-mark & flush userinfo through StateEngine.
	expected := model.SubscriptionUserinfo{
		SubscriptionID: "sub-1",
		Upload:         111,
		Download:       222,
		Total:          999,
		Expire:         1800000000,
		UpdatedAtNs:    555,
	}
	engine.MarkSubscriptionUserinfo("sub-1")
	if err := engine.FlushDirtySets(CacheReaders{
		ReadSubscriptionUserinfo: func(subID string) *model.SubscriptionUserinfo {
			if subID == "sub-1" {
				cp := expected
				return &cp
			}
			return nil
		},
	}); err != nil {
		t.Fatalf("FlushDirtySets upsert: %v", err)
	}

	loaded, err := engine.LoadAllSubscriptionUserinfo()
	if err != nil || len(loaded) != 1 || loaded[0] != expected {
		t.Fatalf("LoadAllSubscriptionUserinfo = %+v, err=%v; want [%+v]", loaded, err, expected)
	}

	// Insert an orphan userinfo row and verify RepairConsistency removes only the orphan.
	if err := engine.BulkUpsertSubscriptionUserinfo([]model.SubscriptionUserinfo{{
		SubscriptionID: "sub-orphan",
		Total:          1234,
	}}); err != nil {
		t.Fatalf("BulkUpsertSubscriptionUserinfo orphan: %v", err)
	}
	if err := RepairConsistency(filepath.Join(dir, "state.db"), engine.CacheRepo.db); err != nil {
		t.Fatalf("RepairConsistency: %v", err)
	}
	loaded, err = engine.LoadAllSubscriptionUserinfo()
	if err != nil || len(loaded) != 1 || loaded[0].SubscriptionID != "sub-1" {
		t.Fatalf("after RepairConsistency = %+v, err=%v", loaded, err)
	}

	// Mark delete & flush removes the record.
	engine.MarkSubscriptionUserinfoDelete("sub-1")
	if err := engine.FlushDirtySets(CacheReaders{}); err != nil {
		t.Fatalf("FlushDirtySets delete: %v", err)
	}
	loaded, err = engine.LoadAllSubscriptionUserinfo()
	if err != nil || len(loaded) != 0 {
		t.Fatalf("after delete = %+v, err=%v; want empty", loaded, err)
	}

	// Verify down migration drops table cleanly and up migration recreates it.
	down, err := migrationsFS.ReadFile("migrations/cache/000004_subscription_userinfo.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.CacheRepo.db.Exec(string(down)); err != nil {
		t.Fatalf("down migration: %v", err)
	}
	if _, err := engine.CacheRepo.db.Exec("UPDATE schema_migrations SET version = 3"); err != nil {
		t.Fatal(err)
	}
	if err := MigrateCacheDB(engine.CacheRepo.db); err != nil {
		t.Fatalf("re-apply MigrateCacheDB: %v", err)
	}
	if loaded, err := engine.LoadAllSubscriptionUserinfo(); err != nil || len(loaded) != 0 {
		t.Fatalf("after re-migrate = %+v, err=%v", loaded, err)
	}
}
