package autocontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestFriendCareOnlyCountsConfirmedEffectiveResponses(t *testing.T) {
	for _, test := range []struct {
		name string
		feed bool
		raw  string
		want bool
		err  bool
	}{
		{"feed effective", true, `{"data":{"response":{"field_1":0}}}`, true, false},
		{"feed full", true, `{"data":{"response":{"field_1":1}}}`, false, false},
		{"feed string code", true, `{"data":{"response":{"field_1":"0"}}}`, true, false},
		{"feed missing", true, `{"data":{"response":{}}}`, false, true},
		{"feed unknown", true, `{"data":{"response":{"field_1":5}}}`, false, true},
		{"bath effective", false, `{"data":{"response":{"field_2":20}}}`, true, false},
		{"bath no delta", false, `{"data":{"response":{"field_2":0}}}`, false, false},
		{"bath missing", false, `{"data":{"response":{"is_clean":false}}}`, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := friendCareEffect(json.RawMessage(test.raw), test.feed)
			if got != test.want || (err != nil) != test.err {
				t.Fatalf("effective=%v err=%v", got, err)
			}
		})
	}
}

func TestFriendCareBackoffIsBoundedAndClearsOnHealthyCheck(t *testing.T) {
	s := newFriendCareFixture(t, 1, func(string, map[string]any) (any, error) { return nil, nil })
	ctx := context.Background()
	var previous int64
	for attempt := 0; attempt < 8; attempt++ {
		if err := s.beginFriendCheck(ctx, 1, "2000001", "feed_friend"); err != nil {
			t.Fatal(err)
		}
		if err := s.finishFriendCheck(ctx, 1, "2000001", "feed_friend", true, 0); err != nil {
			t.Fatal(err)
		}
		var after int64
		if err := s.db.QueryRow(`SELECT retry_after FROM pet_friend_checks WHERE kind='feed_friend'`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after < previous || after > time.Now().Add(30*time.Minute+time.Second).Unix() {
			t.Fatalf("unbounded or non-increasing backoff %d after %d", after, previous)
		}
		previous = after
	}
	if err := s.finishFriendCheck(ctx, 1, "2000001", "feed_friend", false, time.Minute); err != nil {
		t.Fatal(err)
	}
	var failures int
	if err := s.db.QueryRow(`SELECT failures FROM pet_friend_checks WHERE kind='feed_friend'`).Scan(&failures); err != nil || failures != 0 {
		t.Fatalf("healthy check did not clear failures: %d err=%v", failures, err)
	}
}

func TestFriendCareRefreshesStalePetIDFromLiveProfile(t *testing.T) {
	s := newFriendCareFixture(t, 1, func(string, map[string]any) (any, error) {
		return friendCareTestProfile("new", 10), nil
	})
	candidate, found, err := pickFriendCareFixture(s, true, nil)
	if err != nil || !found || candidate.friendPetID != "pet-new" {
		t.Fatalf("did not use live pet ID: %+v found=%v err=%v", candidate, found, err)
	}
}

func TestFriendCareSuccessCounterAndLogRollbackTogether(t *testing.T) {
	s := newFriendCareFixture(t, 1, func(string, map[string]any) (any, error) { return nil, nil })
	if _, err := s.db.Exec(`CREATE TRIGGER fail_care_log BEFORE INSERT ON pet_auto_control_logs
		BEGIN SELECT RAISE(ABORT, 'injected log failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.saveFriendCareSuccess(context.Background(), 1, "2000001", "feed_friend", nil); err == nil {
		t.Fatal("expected failure")
	}
	var count int
	if err := s.db.QueryRow(`SELECT auto_feed_friend_daily_count FROM pet_auto_control_configs`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial count committed: %d err=%v", count, err)
	}
}

func TestAutoBatheFriendDoesNotCountZeroOrUnknownEffect(t *testing.T) {
	for _, delta := range []int{-1, 0, 20} {
		t.Run(fmt.Sprint(delta), func(t *testing.T) {
			s := newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
				switch action {
				case "qqpet_get_other_user_pet":
					return friendCareTestProfile(request["friend_uin"].(string), 10), nil
				case "qqpet_get_bath_catalog":
					return map[string]any{"response": map[string]any{"items": []any{map[string]any{"item_id": "bath1", "name": "soap"}}}}, nil
				case "qqpet_get_bath_inventory":
					return map[string]any{"response": map[string]any{"items": []any{map[string]any{"item_id": "bath1", "balance": 100}}}}, nil
				case "friend.bathe":
					if delta < 0 {
						return map[string]any{"submitted": true}, nil
					}
					return map[string]any{"submitted": true, "effect_verified": delta > 0}, nil
				default:
					return nil, fmt.Errorf("unexpected action %s", action)
				}
			})
			s.petIDCache.Store(int64(10001), "own-pet")
			s.runAutoBatheFriend(context.Background(), 1, "10001", Config{
				AutoBatheFriendEnabled: true, AutoBatheFriendThreshold: 30, AutoBatheFriendItem: "soap",
			})
			var count int
			if err := s.db.QueryRow(`SELECT auto_bathe_friend_daily_count FROM pet_auto_control_configs`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			want := 0
			if delta > 0 {
				want = 1
			}
			if count != want {
				t.Fatalf("count=%d want %d", count, want)
			}
		})
	}
}
