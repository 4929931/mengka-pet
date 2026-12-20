package autocontrol

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/friendlibrary"
)

func publishInteractionLibrary(db database.Store, id int64, items []friendlibrary.Entry) error {
	if _, err := db.Exec(`INSERT INTO qq_friend_refresh_states(qq_binding_id,status,job_token) VALUES(?,'running','manual-test')
		ON CONFLICT(qq_binding_id) DO UPDATE SET status='running',job_token='manual-test'`, id); err != nil {
		return err
	}
	return friendlibrary.PublishManual(context.Background(), db, id, "manual-test", items, "test manual")
}

func interactionEntry(qq string) friendlibrary.Entry {
	return friendlibrary.Entry{FriendQQ: qq, Nickname: "fixed", HasPet: true, PetKnown: true, PetID: "pet-" + qq, HasSpark: true}
}

func TestUninitializedLibraryPausesThreeFriendFeaturesWithoutNetwork(t *testing.T) {
	var calls atomic.Int64
	s := newFriendCareFixture(t, 2, func(string, map[string]any) (any, error) { calls.Add(1); return map[string]any{}, nil })
	worker := &bindingWorker{}
	s.workers[1] = worker
	ctx := context.Background()
	s.runAutoPoke(ctx, 1, "10001", Config{AutoPokeEnabled: true})
	s.runTouchFriend(ctx, 1, "10001")
	s.runCoinBagFriend(ctx, 1, "10001", "my-pet", Config{})
	if calls.Load() != 0 {
		t.Fatal("uninitialized library fell back to live/cached friends")
	}
	var done string
	if err := s.db.QueryRow("SELECT COALESCE(auto_touch_friend_last_run_at,'') FROM pet_auto_control_configs WHERE qq_binding_id=1").Scan(&done); err != nil || done != "" {
		t.Fatal("paused touch marked daily complete")
	}
	got, err := friendlibrary.Load(ctx, s.db, 1)
	if err != nil || got.Initialized {
		t.Fatal("automatic work created a library")
	}
}

func TestThreeFeaturesUseOnlyOwnPublishedRosterAndNeverRewriteIt(t *testing.T) {
	var likes, touches, metrics, relations atomic.Int64
	s := newFriendCareFixture(t, 2, func(action string, request map[string]any) (any, error) {
		switch action {
		case "get_bot_list":
			return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
		case "friend.poke":
			likes.Add(1)
			if fmt.Sprint(request["friend_id"]) != "2000002" {
				return nil, fmt.Errorf("outside library target")
			}
			return map[string]any{"submitted": true, "effect_verified": true}, nil
		case "qqpet_get_other_user_pet":
			return friendCareTestProfile("2000002", 100), nil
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
			if request["cmd"] == "OidbSvcTrpcTcp.0x985d_0" {
				return bagTestRank([][3]string{{"2000001", "pet-2000001", "outside-bag"}, {"2000002", "pet-2000002", "bag"}}), nil
			}
			metrics.Add(1)
			if bagTestRequestPet(request) != "pet-2000002" {
				return nil, fmt.Errorf("wrong metrics target")
			}
			return bagTestMetrics("pet-2000002", ""), nil
		case "qqpet_get_relation_list":
			relations.Add(1)
		}
		return map[string]any{"response": map[string]any{}}, nil
	})
	if _, err := s.db.Exec("INSERT INTO qq_bindings(id,qq_number) VALUES(2,'10002')"); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000002")}); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 2, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	before, _ := friendlibrary.Load(context.Background(), s.db, 1)
	for _, name := range []string{"auto_poke_enabled", "auto_touch_friend_enabled", "auto_coin_bag_friend_enabled"} {
		if err := SaveSwitch(context.Background(), s.db, 1, name, true); err != nil {
			t.Fatal(err)
		}
	}
	s.workers[1] = &bindingWorker{}
	s.runAutoPoke(context.Background(), 1, "10001", Config{AutoPokeEnabled: true})
	s.runCoinBagFriend(context.Background(), 1, "10001", "my-pet", Config{})
	if ok, _ := s.touchLibraryFriend(context.Background(), 1, 10001, "2000002"); !ok {
		t.Fatal("published spark friend not touched")
	}
	if ok, _ := s.touchLibraryFriend(context.Background(), 1, 10001, "2000001"); ok {
		t.Fatal("other account's friend touched")
	}
	s.claimOneFriendCoinBag(context.Background(), 1, coinBagClaimItem{qq: "10001", myPetID: "mine", friendQQ: "2000001", friendPetID: "pet-2000001", coinbagID: "bag"})
	after, _ := friendlibrary.Load(context.Background(), s.db, 1)
	if likes.Load() != 1 || touches.Load() != 1 || metrics.Load() != 1 || relations.Load() != 0 {
		t.Fatalf("likes=%d touches=%d metrics=%d relations=%d", likes.Load(), touches.Load(), metrics.Load(), relations.Load())
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("execution changed fixed roster")
	}
}

func TestFriendWithoutSparkCannotBeTouchedAfterInFlightInspection(t *testing.T) {
	var touches atomic.Int64
	var store database.Store
	s := newFriendCareFixture(t, 1, func(action string, _ map[string]any) (any, error) {
		if action == "qqpet_get_other_user_pet" {
			item := interactionEntry("2000001")
			item.HasSpark = false
			if err := publishInteractionLibrary(store, 1, []friendlibrary.Entry{item}); err != nil {
				return nil, err
			}
			return friendCareTestProfile("2000001", 100), nil
		}
		if action == "qqpet_touch_friend_pet" {
			touches.Add(1)
		}
		return map[string]any{}, nil
	})
	store = s.db
	if err := SaveSwitch(context.Background(), s.db, 1, "auto_touch_friend_enabled", true); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.touchLibraryFriend(context.Background(), 1, 10001, "2000001"); ok || touches.Load() != 0 {
		t.Fatal("friend without spark received a new touch")
	}
}

func TestQueuedBagRechecksRosterAfterMetricsBeforeClaim(t *testing.T) {
	var claims atomic.Int64
	var store database.Store
	s := newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" {
			item := interactionEntry("2000001")
			item.PetID = "changed-pet"
			if err := publishInteractionLibrary(store, 1, []friendlibrary.Entry{item}); err != nil {
				return nil, err
			}
			return bagTestMetrics("pet-2000001", "bag"), nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9d71_0" {
			claims.Add(1)
		}
		return map[string]any{}, nil
	})
	store = s.db
	if err := SaveSwitch(context.Background(), s.db, 1, "auto_coin_bag_friend_enabled", true); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	s.claimOneFriendCoinBag(context.Background(), 1, coinBagClaimItem{qq: "10001", myPetID: "mine", friendQQ: "2000001", friendPetID: "pet-2000001", coinbagID: "bag"})
	if claims.Load() != 0 {
		t.Fatal("claim used stale roster after refresh")
	}
}

func TestOwnBagStillExecutesWithoutAnyFriendLibrary(t *testing.T) {
	var metrics, claims atomic.Int64
	s := newFriendCareFixture(t, 0, func(action string, request map[string]any) (any, error) {
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" {
			metrics.Add(1)
			return bagTestMetrics("own-pet", "own-bag"), nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9d71_0" {
			claims.Add(1)
			return bagTestClaim("own-pet", "own-bag"), nil
		}
		return map[string]any{"response": map[string]any{}}, nil
	})
	if err := SaveSwitch(context.Background(), s.db, 1, "auto_coin_bag_self_enabled", true); err != nil {
		t.Fatal(err)
	}
	s.claimOwnCoinBag(context.Background(), 1, "10001", "own-pet")
	if metrics.Load() != 1 || claims.Load() != 1 {
		t.Fatal("own bag was accidentally gated by friend library")
	}
	if ready, err := friendlibrary.Ready(context.Background(), s.db, 1); err != nil || ready {
		t.Fatal("own bag initialized a friend library")
	}
}

func TestTouchWithoutConfirmedSparksExplainsSkipWithoutNetwork(t *testing.T) {
	var calls atomic.Int64
	s := newFriendCareFixture(t, 1, func(string, map[string]any) (any, error) { calls.Add(1); return nil, nil })
	entry := interactionEntry("2000002")
	entry.HasSpark = false
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{entry}); err != nil {
		t.Fatal(err)
	}
	s.runTouchFriend(context.Background(), 1, "10001")
	if calls.Load() != 0 {
		t.Fatal("attempted touch without confirmed spark")
	}
	var message string
	if err := s.db.QueryRow("SELECT message FROM pet_auto_control_logs WHERE action='touch_friend' ORDER BY id DESC LIMIT 1").Scan(&message); err != nil || !strings.Contains(message, "请刷新好友列表同步关系") {
		t.Fatalf("missing skip diagnostic: %q %v", message, err)
	}
	state, err := LoadState(context.Background(), s.db, 1)
	if err != nil || !strings.Contains(state.TouchFriendNotice, "未执行") {
		t.Fatalf("missing card diagnostic: %+v %v", state, err)
	}
}

func TestUnverifiedPokeDoesNotCountSuccessOrResubmitToday(t *testing.T) {
	var calls atomic.Int64
	s := newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
		if action == "friend.poke" {
			calls.Add(1)
			return map[string]any{"submitted": true, "effect_verified": false}, nil
		}
		return map[string]any{}, nil
	})
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000002")}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSwitch(context.Background(), s.db, 1, "auto_poke_enabled", true); err != nil {
		t.Fatal(err)
	}
	s.workers[1] = &bindingWorker{}
	s.runAutoPoke(context.Background(), 1, "10001", Config{AutoPokeEnabled: true})
	s.workers[1] = &bindingWorker{}
	s.runAutoPoke(context.Background(), 1, "10001", Config{AutoPokeEnabled: true})
	cfg, err := LoadConfig(context.Background(), s.db, 1)
	if err != nil || calls.Load() != 1 || cfg.AutoPokeDailyCount != 0 {
		t.Fatalf("unverified effect counted/replayed: calls=%d count=%d err=%v", calls.Load(), cfg.AutoPokeDailyCount, err)
	}
}
