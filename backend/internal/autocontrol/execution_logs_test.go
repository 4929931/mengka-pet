package autocontrol

import (
	"context"
	"testing"
)

func TestExecutionHistoryCursor(t *testing.T) {
	db := newPokeWaitTestDB(t)
	ctx := context.Background()
	if _, err := db.Exec("INSERT INTO qq_bindings (id, qq_number, node_id, service_expires_at) VALUES (1, '10001', 1, '2030-01-01'), (2, '10002', 1, '2030-01-01')"); err != nil {
		t.Fatal(err)
	}
	insertLog(ctx, db, 1, "config", "", "", true, "enabled", "auto_feed_enabled")
	insertLog(ctx, db, 2, "feed", "", "", true, "another account", "")
	insertLog(ctx, db, 1, "feed", "", "", true, "ok", "private")
	first, err := LoadExecutionLogs(ctx, db, 1, 1, 0)
	if err != nil || len(first) != 1 || first[0].Action != "feed" || first[0].Details != "" {
		t.Fatalf("first page %#v %v", first, err)
	}
	insertLog(ctx, db, 1, "feed", "", "", true, "new", "")
	older, err := LoadExecutionLogs(ctx, db, 1, 10, first[0].ID)
	if err != nil || len(older) != 1 || older[0].Details != "auto_feed_enabled" {
		t.Fatalf("older page %#v %v", older, err)
	}
}
