package expiry

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/taskgroups"
)

func TestExpiryRegistersInIndependentMaintenanceGroup(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	engine := taskgroups.New(context.Background(), taskgroups.Options{})
	defer engine.Stop()
	s := NewSweeper(db, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseTaskGroups(engine)
	s.Start(context.Background())
	stats := engine.Snapshot()
	if stats.Registered[taskgroups.Maintenance] != 1 || stats.Registered[taskgroups.Core] != 0 ||
		stats.Registered[taskgroups.Daily] != 0 || stats.Registered[taskgroups.Interaction] != 0 {
		t.Fatalf("expiry shared another task group: %+v", stats)
	}
	s.Stop()
}
