package autopk

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

 
func newHireTestDB(t *testing.T) database.Store {
	t.Helper()
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001');
		INSERT INTO pet_profiles(qq_binding_id, pet_id) VALUES(1,'pet-1')`); err != nil {
		t.Fatal(err)
	}
	return db
}

type hireTestClient struct {
	Client
	status      json.RawMessage
	notices     []mokant.HiredNotice
	fetches     int
	recalls     int
	recallStory string
}

func (c *hireTestClient) GetPetStatus(context.Context, int64, string) (json.RawMessage, error) {
	return c.status, nil
}
func (c *hireTestClient) RecallPet(_ context.Context, _ int64, _, storyID string) (json.RawMessage, error) {
	c.recalls++
	c.recallStory = storyID
	return json.RawMessage(`{"ok":true}`), nil
}
func (c *hireTestClient) FetchHiredNotices(context.Context, int64) ([]mokant.HiredNotice, error) {
	c.fetches++
	return c.notices, nil
}

func hireWorkStatus(story string, startedAt int64, duration, remaining int64) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{
		"activity": "work", "story_id": story,
		"start_time": startedAt, "total_seconds": duration, "left_seconds": remaining,
	})
	return raw
}

func TestCheckHireRecallHiredConfirmedByNotice(t *testing.T) {
	db := newHireTestDB(t)
	now := timeutil.Current().Unix()
	client := &hireTestClient{
		status:  hireWorkStatus("work-1", now-60, 3600, 3540),
		notices: []mokant.HiredNotice{{Employer: "小明", AtMillis: (now - 60) * 1000, Scene: 6400}},
	}
	s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	state := newHireRecallState()
	cfg := Config{RecallOnHire: true}
	s.checkHireRecall(context.Background(), 1, "10001", cfg, state)
	if client.recalls != 1 || client.recallStory != "work-1" {
		t.Fatalf("recalls=%d story=%q fetches=%d", client.recalls, client.recallStory, client.fetches)
	}
	 
	s.checkHireRecall(context.Background(), 1, "10001", cfg, state)
	if client.recalls != 1 {
		t.Fatalf("duplicate recall=%d", client.recalls)
	}
	 
	var detected int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pet_auto_pk_logs WHERE action='hire_detected'`).Scan(&detected); err != nil {
		t.Fatal(err)
	}
	if detected != 1 {
		t.Fatalf("hire_detected logs=%d want 1", detected)
	}
}

func TestCheckHireRecallIgnoresOwnWorkAndNoNotice(t *testing.T) {
	db := newHireTestDB(t)
	 
	if _, err := db.Exec(`INSERT INTO pet_auto_control_states(qq_binding_id, current_story_id, running) VALUES(1,'own-story',1)`); err != nil {
		t.Fatal(err)
	}
	now := timeutil.Current().Unix()
	client := &hireTestClient{
		status:  hireWorkStatus("own-story", now-60, 3600, 3540),
		notices: []mokant.HiredNotice{{Employer: "小明", AtMillis: (now - 60) * 1000, Scene: 6400}},
	}
	s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire: true}, newHireRecallState())
	if client.recalls != 0 || client.fetches != 0 {
		t.Fatalf("own work should not fetch notices or recall: recalls=%d fetches=%d", client.recalls, client.fetches)
	}

	 
	db2 := newHireTestDB(t)
	client2 := &hireTestClient{
		status:  hireWorkStatus("work-2", now-60, 3600, 3540),
		notices: []mokant.HiredNotice{{Employer: "小红", AtMillis: (now - 7200) * 1000, Scene: 6400}},
	}
	s2 := NewScheduler(db2, client2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s2.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire: true}, newHireRecallState())
	if client2.recalls != 0 {
		t.Fatalf("stale notice should not confirm hire: recalls=%d", client2.recalls)
	}
	if client2.fetches == 0 {
		t.Fatalf("expected notice fetch when not matched")
	}
}

func TestCheckHireRecall75WaitsForProgress(t *testing.T) {
	db := newHireTestDB(t)
	now := timeutil.Current().Unix()
	 
	client := &hireTestClient{
		status:  hireWorkStatus("work-3", now-1800, 3600, 1800),
		notices: []mokant.HiredNotice{{Employer: "小明", AtMillis: (now - 1800) * 1000, Scene: 6400}},
	}
	s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	state := newHireRecallState()
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire75: true}, state)
	if client.recalls != 0 {
		t.Fatalf("below 75%% should not recall: recalls=%d", client.recalls)
	}
	if !state.confirmed["work-3"] {
		t.Fatalf("below 75%% should still confirm hire: state=%+v", state)
	}
	 
	client.notices = nil
	client.status = hireWorkStatus("work-3", now-2880, 3600, 720)
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire75: true}, state)
	if client.recalls != 1 || client.recallStory != "work-3" {
		t.Fatalf("at 75%% should recall: recalls=%d story=%q", client.recalls, client.recallStory)
	}
}

func TestHireNoticeMatchRespectsWindowAndBinding(t *testing.T) {
	nowMs := int64(1_000_000_000)
	notices := []mokant.HiredNotice{
		{Employer: "A", AtMillis: nowMs - 50_000, Scene: 6400},
		{Employer: "B", AtMillis: nowMs - 1000, Scene: 6400},
	}
	 
	startedAt := (nowMs - 60_000) / 1000
	got := hireNoticeMatch(notices, "s1", startedAt, 3600, 60, nowMs, map[string]string{})
	if got == nil || got.Employer != "A" {
		t.Fatalf("got=%+v", got)
	}
	 
	got = hireNoticeMatch(notices, "s1", startedAt, 3600, 60, nowMs, map[string]string{noticeKey(notices[0]): "other"})
	if got == nil || got.Employer != "B" {
		t.Fatalf("bound notice should be skipped: got=%+v", got)
	}
	 
	if got := hireNoticeMatch(notices, "s1", (nowMs-7200_000)/1000, 3600, 7200, nowMs, map[string]string{}); got != nil {
		t.Fatalf("out of window should be nil: %+v", got)
	}
}

func TestHireNoticeThrottledAndOldNoticeNotReusedForNextStory(t *testing.T) {
	db := newHireTestDB(t)
	now := timeutil.Current().Unix()
	client := &hireTestClient{
		status:  hireWorkStatus("work-a", now-1800, 3600, 1800),
		notices: []mokant.HiredNotice{{Employer: "小明", AtMillis: (now - 1800) * 1000, Scene: 6400}},
	}
	s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	state := newHireRecallState()
	 
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire75: true}, state)
	if client.fetches != 1 || !state.confirmed["work-a"] {
		t.Fatalf("fetches=%d confirmed=%v", client.fetches, state.confirmed)
	}
	 
	client.status = hireWorkStatus("work-b", now-7200, 3600, 3600)
	client.notices = []mokant.HiredNotice{{Employer: "小红", AtMillis: (now - 60) * 1000, Scene: 6400}}
	 
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire: true}, state)
	if state.confirmed["work-b"] {
		t.Fatalf("work-b should not be confirmed: %+v", state)
	}
	if client.fetches != 1 {
		t.Fatalf("notice fetch should be throttled within window: fetches=%d", client.fetches)
	}
	if state.known[noticeKey(client.notices[0])] == "work-a" {
		t.Fatalf("old notice of work-a must not be given to work-b")
	}
}

func TestHirePendingNoticeNotReusedByNextStory(t *testing.T) {
	db := newHireTestDB(t)
	now := timeutil.Current().Unix()
	 
	 
	client := &hireTestClient{
		status:  hireWorkStatus("work-x", now-120, 3600, 3000),
		notices: []mokant.HiredNotice{{Employer: "旧雇主", AtMillis: (now - 60) * 1000, Scene: 6400}},
	}
	s := NewScheduler(db, client, slog.New(slog.NewTextHandler(io.Discard, nil)))
	state := newHireRecallState()
	state.notices = client.notices
	state.lastFetch = time.Now()
	state.mine["work-x"] = true  
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire: true}, state)
	if len(state.pending) == 0 {
		t.Fatalf("expected pending notice recorded for current story: %+v", state)
	}
	 
	client.status = hireWorkStatus("work-y", now-30, 3600, 3570)
	s.checkHireRecall(context.Background(), 1, "10001", Config{RecallOnHire: true}, state)
	if state.confirmed["work-y"] {
		t.Fatalf("old notice must not confirm next story: known=%v", state.known)
	}
}
