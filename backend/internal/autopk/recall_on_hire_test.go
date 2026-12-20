package autopk

import (
	"context"
	"testing"

	"qq-pet/backend/internal/database"
)

func TestEnableRecallOnHireUpsertsConfig(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings (id,qq_number) VALUES (1,'10001')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	 
	if err := EnableRecallOnHire(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.RecallOnHire || cfg.Enabled || cfg.TargetStarts != 10 || cfg.StartTime != "06:00" || cfg.HireRecallInterval != hireRecallDefaultSec {
		t.Fatalf("auto-created config = %+v", cfg)
	}
	 
	cfg.RecallOnHire = false
	cfg.RecallOnHire75 = true
	cfg.HireRecallInterval = 4
	if err := SaveConfig(ctx, db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE pet_auto_pk_configs SET enabled=1 WHERE qq_binding_id=1`); err != nil {
		t.Fatal(err)
	}
	if err := EnableRecallOnHire(ctx, db, 1); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !got.RecallOnHire || !got.Enabled || !got.RecallOnHire75 || got.HireRecallInterval != 4 {
		t.Fatalf("updated config = %+v", got)
	}
}
