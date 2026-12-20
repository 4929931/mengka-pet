package autocontrol

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

func warmGroupedBotCache(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.client.StartBotCache(ctx)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	for {
		if status, _, ok := s.client.CachedBotStatus(10001); ok && status == 1 {
			return
		}
		select {
		case <-timeout.C:
			t.Fatal("local bot cache not ready")
		case <-ticker.C:
		}
	}
}

func TestGroupedControlRegistersSeparateLanesWithoutResettingCounters(t *testing.T) {
	s := newFriendCareFixture(t, 0, func(string, map[string]any) (any, error) { return map[string]any{}, nil })
	today := timeutil.Current().Format("2006-01-02")
	if _, err := s.db.Exec(`UPDATE pet_auto_control_configs SET auto_feed_friend_enabled=0,auto_bathe_friend_enabled=0,
		auto_poke_daily_count=7,last_reset_date=? WHERE qq_binding_id=1`, today); err != nil {
		t.Fatal(err)
	}
	engine := taskgroups.New(context.Background(), taskgroups.Options{})
	defer engine.Stop()
	s.UseTaskGroups(engine)
	s.Start(context.Background())
	defer s.Stop()
	s.StartBinding(context.Background(), 1, "10001")
	stats := engine.Snapshot()
	if stats.Registered[taskgroups.Core] != 2 || stats.Registered[taskgroups.Interaction] != 8 ||
		stats.Registered[taskgroups.Daily] != 1 {
		t.Fatalf("wrong lane registrations: %+v", stats)
	}
	s.StopBinding(1)
	var count int
	if err := s.db.QueryRow("SELECT auto_poke_daily_count FROM pet_auto_control_configs WHERE qq_binding_id=1").Scan(&count); err != nil || count != 7 {
		t.Fatal("scheduler registration reset progress")
	}
}

func TestGroupedTouchUsesOneFriendAndReturnsGapInsteadOfSleeping(t *testing.T) {
	var touches atomic.Int64
	s := newFriendCareFixture(t, 2, func(action string, request map[string]any) (any, error) {
		switch action {
		case "get_bot_list":
			return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
		case "qqpet_get_other_user_pet":
			return friendCareTestProfile("2000001", 100), nil
		case "qqpet_get_user_pet":
			return friendCareTestProfile("10001", 100), nil
		case "send_packet":
			if request["cmd"] == "OidbSvcTrpcTcp.0x99c2_0" {
				touches.Add(1)
				return "2200", nil
			}
			if request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" && strings.HasSuffix(fmt.Sprint(request["data"]), "120105") {
				return touchTestCoinsHex(100 + touches.Load()), nil
			}
		}
		return map[string]any{"response": map[string]any{}}, nil
	})
	if _, err := s.db.Exec("UPDATE pet_auto_control_configs SET auto_touch_friend_enabled=1 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001"), interactionEntry("2000002")}); err != nil {
		t.Fatal(err)
	}
	warmGroupedBotCache(t, s)
	worker := &bindingWorker{groupTouch: &groupTouchRound{day: timeutil.Current().Format("2006-01-02"), revision: 1,
		friends: []string{"2000001", "2000002"}}}
	ctx := context.Background()
	now := timeutil.Current()
	rhythm := Rhythm{QuietEnabled: true, QuietStart: now.Add(-time.Hour).Format("15:04"),
		QuietEnd: now.Add(time.Hour).Format("15:04"), DetectionIntervalSeconds: 15}
	if err := SaveRhythm(ctx, s.db, 1, rhythm); err != nil {
		t.Fatal(err)
	}
	paused := s.runGroupedTouch(ctx, worker, 1, "10001")
	if paused.Err != nil || touches.Load() != 0 || worker.groupTouch.cursor != 0 {
		t.Fatalf("quiet hours advanced the touch round: %+v", paused)
	}
	rhythm.QuietEnabled = false
	if err := SaveRhythm(ctx, s.db, 1, rhythm); err != nil {
		t.Fatal(err)
	}
	result := s.runGroupedTouch(context.Background(), worker, 1, "10001")
	if result.Err != nil || touches.Load() != 1 || worker.groupTouch.cursor != 1 ||
		result.After < touchFriendGapMin || result.After > touchFriendGapMax {
		t.Fatalf("not a single yielding step: %+v touched=%d", result, touches.Load())
	}
}

func TestGroupedCoinScanAdvancesWithoutRuntimeCacheAndNeverChangesRoster(t *testing.T) {
	var metrics atomic.Int64
	s := newFriendCareFixture(t, 0, func(action string, request map[string]any) (any, error) {
		if action == "get_bot_list" {
			return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" {
			metrics.Add(1)
			return bagTestMetrics("", ""), nil
		}
		return map[string]any{"response": map[string]any{"items": []any{}}}, nil
	})
	if _, err := s.db.Exec("UPDATE pet_auto_control_configs SET auto_coin_bag_friend_enabled=1 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	entries := []friendlibrary.Entry{interactionEntry("2000001"), interactionEntry("2000002")}
	if err := publishInteractionLibrary(s.db, 1, entries); err != nil {
		t.Fatal(err)
	}
	before, _ := friendlibrary.Load(context.Background(), s.db, 1)
	warmGroupedBotCache(t, s)
	worker := &bindingWorker{groupCoin: &groupCoinRound{revision: 1, friends: entries, myPetID: "own"}}
	s.workers[1] = worker
	for i := 1; i <= 2; i++ {
		result := s.runGroupedCoinScan(context.Background(), worker, 1, "10001")
		if result.Err != nil || metrics.Load() != int64(i) || worker.groupCoin.cursor != i {
			t.Fatalf("scan did not advance: %+v", result)
		}
	}
	if result := s.runGroupedCoinScan(context.Background(), worker, 1, "10001"); result.Err != nil || worker.groupCoin != nil {
		t.Fatalf("scan did not finish: %+v", result)
	}
	after, _ := friendlibrary.Load(context.Background(), s.db, 1)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("scan changed library")
	}
	var cache int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM qq_friends").Scan(&cache); err != nil || cache != 0 {
		t.Fatal("scan imported runtime cache rows")
	}
}

func TestGroupedTouchDoesNotReplayFailedSubmissionAfterRevisionOrWorkerChange(t *testing.T) {
	var touches atomic.Int64
	s := newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
		if action == "get_bot_list" {
			return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
		}
		if action == "qqpet_get_other_user_pet" {
			return friendCareTestProfile("2000001", 100), nil
		}
		if action == "qqpet_get_user_pet" {
			return friendCareTestProfile("10001", 100), nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" && strings.HasSuffix(fmt.Sprint(request["data"]), "120105") {
			return touchTestCoinsHex(100), nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x99c2_0" {
			touches.Add(1)
			return nil, errors.New("result unknown")
		}
		return map[string]any{"response": map[string]any{}}, nil
	})
	if _, err := s.db.Exec("UPDATE pet_auto_control_configs SET auto_touch_friend_enabled=1 WHERE qq_binding_id=1"); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	warmGroupedBotCache(t, s)
	worker := &bindingWorker{groupTouch: &groupTouchRound{day: timeutil.Current().Format("2006-01-02"), revision: 1, friends: []string{"2000001"}}}
	if result := s.runGroupedTouch(context.Background(), worker, 1, "10001"); result.Err == nil || touches.Load() != 1 {
		t.Fatal("failed submission not exercised")
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	s.runGroupedTouch(context.Background(), worker, 1, "10001")
	s.runGroupedTouch(context.Background(), &bindingWorker{}, 1, "10001")
	if touches.Load() != 1 {
		t.Fatal("ambiguous request replayed after refresh/restart")
	}
}
