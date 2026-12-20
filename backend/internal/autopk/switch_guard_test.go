package autopk

import (
	"context"
	"testing"

	"qq-pet/backend/internal/database"
)

func TestPKCareHonorsIndividualSwitchesAndRecallIsIndependent(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings (id,qq_number) VALUES (1,'10001');
		INSERT INTO pet_auto_control_configs (qq_binding_id,auto_feed_enabled,auto_bathe_enabled) VALUES (1,0,1);
		INSERT INTO pet_auto_pk_configs (qq_binding_id,enabled,target_starts,recall_on_hire,recall_on_hire_75) VALUES (1,1,10,0,1)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s := &Scheduler{db: db}
	if s.careAllowed(ctx, 1, true) || !s.careAllowed(ctx, 1, false) {
		t.Fatal("PK must not override individual care flags")
	}
	if _, err := db.Exec("UPDATE pet_auto_pk_configs SET enabled=0 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	if s.careAllowed(ctx, 1, false) || s.recallAllowed(ctx, 1, false) || !s.recallAllowed(ctx, 1, true) {
		t.Fatal("PK stop must stop its own care without disabling threshold recall")
	}
	if _, err := db.Exec("UPDATE pet_auto_pk_configs SET recall_on_hire=1,recall_on_hire_75=0 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	if !s.recallAllowed(ctx, 1, false) {
		t.Fatal("immediate recall should ignore threshold")
	}
	if _, err := db.Exec("UPDATE pet_auto_pk_configs SET recall_on_hire=0 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	if s.recallAllowed(ctx, 1, true) {
		t.Fatal("both recall switches are off")
	}
}

func TestPKRestartDoesNotResetProgressOrRecall(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings (id,qq_number) VALUES (1,'10001');
		INSERT INTO pet_auto_pk_configs (qq_binding_id,enabled,target_starts,recall_on_hire) VALUES (1,0,10,1);
		INSERT INTO pet_auto_pk_states (qq_binding_id,successful_starts,last_opponent_user_id) VALUES (1,7,'20001')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s := NewScheduler(db, nil, nil)
	if err := s.Enable(ctx, 1, "10001"); err != nil {
		t.Fatal(err)
	}
	state, err := LoadState(ctx, db, 1)
	if err != nil || state.SuccessfulStarts != 7 || state.LastOpponentUserID != "20001" {
		t.Fatalf("PK progress changed: %+v err=%v", state, err)
	}
	cfg, err := LoadConfig(ctx, db, 1)
	if err != nil || !cfg.Enabled || !cfg.RecallOnHire || cfg.TargetStarts != 10 || cfg.StartTime != "06:00" {
		t.Fatalf("recall settings changed or PK not enabled: %+v err=%v", cfg, err)
	}
}
