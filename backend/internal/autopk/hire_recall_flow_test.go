package autopk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"qq-pet/backend/internal/database"
)

type recallFlowClient struct {
	Client
	inside     bool
	status     json.RawMessage
	statusErr  error
	recalls    int
	freshReads int
}

func (c *recallFlowClient) WithPetStateFlow(ctx context.Context, _ int64, run func(context.Context) error) error {
	c.inside = true
	defer func() { c.inside = false }()
	return run(ctx)
}
func (c *recallFlowClient) GetPetStatus(context.Context, int64, string) (json.RawMessage, error) {
	if !c.inside {
		return nil, errors.New("status read outside the protected transition")
	}
	c.freshReads++
	return c.status, c.statusErr
}
func (c *recallFlowClient) RecallPet(context.Context, int64, string, string) (json.RawMessage, error) {
	if !c.inside {
		return nil, errors.New("recall outside the protected transition")
	}
	c.recalls++
	return json.RawMessage(`{"ok":true}`), nil
}

func TestHireRecallReverifiesStorySwitchesAndProgressInsideShortFlow(t *testing.T) {
	for _, state := range []string{"same", "changed_story", "idle", "below_75", "at_75", "disabled", "read_failed"} {
		t.Run(state, func(t *testing.T) {
			db, err := database.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err = database.Migrate(db); err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001');
				INSERT INTO pet_auto_pk_configs(qq_binding_id,recall_on_hire,recall_on_hire_75) VALUES(1,1,0)`); err != nil {
				t.Fatal(err)
			}
			payload := map[string]any{"activity": "work", "story_id": "story", "left_seconds": 25, "total_seconds": 100}
			client := &recallFlowClient{}
			switch state {
			case "changed_story":
				payload["story_id"] = "new-story"
			case "idle":
				payload["activity"] = "idle"
				payload["story_id"] = ""
			case "below_75", "at_75":
				if _, err = db.Exec("UPDATE pet_auto_pk_configs SET recall_on_hire=0,recall_on_hire_75=1"); err != nil {
					t.Fatal(err)
				}
				if state == "below_75" {
					payload["left_seconds"] = 26
				}
			case "disabled":
				if _, err = db.Exec("UPDATE pet_auto_pk_configs SET recall_on_hire=0"); err != nil {
					t.Fatal(err)
				}
			case "read_failed":
				client.statusErr = errors.New("read failed")
			}
			client.status, _ = json.Marshal(payload)
			s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
			s.executeHireRecall(context.Background(), 1, 10001, "pet", "story", "test")
			want := 0
			if state == "same" || state == "at_75" {
				want = 1
			}
			if client.recalls != want || client.freshReads != 1 || client.inside {
				t.Fatalf("recalls=%d reads=%d active=%v", client.recalls, client.freshReads, client.inside)
			}
		})
	}
}
