package autopk

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/taskgroups"
)

type groupedOfflineClient struct{ Client }

func (groupedOfflineClient) CachedBotStatus(int64) (int, time.Time, bool) {
	return 0, time.Now(), true
}

func TestGroupedPKKeepsRecallInCoreAndBattleInDailyWithoutChangingPreferences(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001');
		INSERT INTO pet_auto_pk_configs(qq_binding_id,enabled,target_starts,start_time,hire_recall_interval)
		VALUES(1,1,3,'08:17',9)`); err != nil {
		t.Fatal(err)
	}
	engine := taskgroups.New(context.Background(), taskgroups.Options{})
	defer engine.Stop()
	s := NewScheduler(db, groupedOfflineClient{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseTaskGroups(engine)
	s.Start(context.Background())
	defer s.Stop()
	stats := engine.Snapshot()
	if stats.Registered[taskgroups.Core] != 1 || stats.Registered[taskgroups.Daily] != 1 ||
		stats.Registered[taskgroups.Interaction] != 0 {
		t.Fatalf("wrong PK groups: %+v", stats)
	}
	var starts, interval int
	var startTime string
	if err = db.QueryRow("SELECT target_starts,start_time,hire_recall_interval FROM pet_auto_pk_configs WHERE qq_binding_id=1").
		Scan(&starts, &startTime, &interval); err != nil || starts != 3 || startTime != "08:17" || interval != 9 {
		t.Fatal("grouped registration changed task preferences")
	}
}
