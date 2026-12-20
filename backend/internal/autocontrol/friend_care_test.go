package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/mokant"
)

func newFriendCareTestClient(t *testing.T, handle func(string, map[string]any) (any, error), modernReads ...string) *mokant.Client {
	t.Helper()
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var auth map[string]any
		if conn.ReadJSON(&auth) != nil || conn.WriteJSON(map[string]any{"type": "auth_ok"}) != nil {
			return
		}
		for {
			var frame struct {
				ID     string         `json:"id"`
				Action string         `json:"action"`
				Params map[string]any `json:"params"`
			}
			if conn.ReadJSON(&frame) != nil {
				return
			}
			var data any
			var resultErr error
			var replyCode string
			if frame.Action != "test_ready" {
				request, _ := frame.Params["request"].(map[string]any)
				if frame.Action == "send_packet" || frame.Action == "send_friend_msg" {
					request = frame.Params
				}
				if frame.Action == "qqpet_operation" {
					operation, _ := frame.Params["operation"].(string)
					switch {
					case operation == "activity.start" || operation == "activity.encourage" ||
						operation == "friend.feed" || operation == "friend.bathe" || operation == "friend.poke" || slices.Contains(modernReads, operation):
						data, resultErr = handle(operation, request)
						if resultErr == nil {
							data = map[string]any{"self_id": frame.Params["self_id"], "operation": operation, "response": data}
						}
					default:
						aliases := map[string]string{
							"profile": "qqpet_get_user_pet", "friend.profile": "qqpet_get_other_user_pet",
							"vitals": "qqpet_get_numeric_metrics", "attributes": "qqpet_get_display_value",
							"activity.status": "qqpet_get_pet_story_status", "activity.overview": "qqpet_get_activity_overview",
							"activity.options": "qqpet_get_activity_options", "fatigue": "qqpet_get_care_config",
							"food.catalog": "qqpet_get_feed_times_info", "bath.catalog": "qqpet_get_bath_catalog",
							"bath.inventory": "qqpet_get_bath_inventory",
						}
						if operation == "friend.profile" {
							request["friend_uin"] = request["friend_id"]
						}
						if action := aliases[operation]; action != "" {
							data, resultErr = handle(action, request)
							if operation == "activity.status" {
								if status, ok := data.(map[string]any); ok {
									if status["state_code"] == 0 && status["remaining_seconds"] == 0 && status["story_id"] == nil {
										status["story_id"] = ""
									}
								}
							}
							if resultErr == nil {
								data = map[string]any{"self_id": frame.Params["self_id"], "operation": operation, "response": data}
							}
						} else {
							replyCode = "API_REMOVED"
							resultErr = errors.New("operation unavailable on fixture")
						}
					}
				} else {
					data, resultErr = handle(frame.Action, request)
				}
			}
			reply := map[string]any{"type": "action_result", "id": frame.ID, "ok": resultErr == nil, "data": data}
			if replyCode != "" {
				reply["code"] = replyCode
			}
			if resultErr != nil {
				reply["error"] = resultErr.Error()
			}
			if conn.WriteJSON(reply) != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	client := mokant.NewClient(config.Load(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	client.Configure(host, port, "local-test-only")
	ctx, cancel := context.WithCancel(context.Background())
	client.Start(ctx)
	t.Cleanup(func() { cancel(); client.Stop() })
	ready, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if client.Status().Connected {
			if _, err := client.Action(ready, "test_ready", map[string]any{}); err == nil {
				return client
			}
		}
		select {
		case <-ready.Done():
			t.Fatal("local test framework did not connect")
		case <-ticker.C:
		}
	}
}

func friendCareTestProfile(friend string, value int) any {
	return map[string]any{
		"pet_id": "pet-" + friend,
		"vitals": map[string]any{"hunger": value, "cleanliness": value, "mood": value, "total": 300, "gold": 5},
	}
}

func newFriendCareFixture(t *testing.T, count int, handle func(string, map[string]any) (any, error)) *Scheduler {
	t.Helper()
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings (id, qq_number) VALUES (1, '10001');
		INSERT INTO pet_auto_control_configs (qq_binding_id, auto_feed_friend_enabled, auto_bathe_friend_enabled) VALUES (1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= count; i++ {
		friend := fmt.Sprintf("200%04d", i)
		if _, err := db.Exec(`INSERT INTO qq_friends (qq_binding_id, friend_qq, has_pet, pet_id) VALUES (1, ?, 1, ?)`, friend, "pet-"+friend); err != nil {
			t.Fatal(err)
		}
	}
	return NewScheduler(db, newFriendCareTestClient(t, handle), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func pickFriendCareFixture(s *Scheduler, feed bool, whitelist []string) (careCandidate, bool, error) {
	action, success, skipped := "feed_friend", msgFeedFriendSuccess, msgFeedFriendSkipped
	if !feed {
		action, success, skipped = "bathe_friend", msgBatheFriendSuccess, msgBatheFriendSkipped
	}
	return s.pickCareCandidate(context.Background(), 1, "10001", action, success, skipped, whitelist, 30, feed)
}

func TestFriendCareReachesBeyondFirstFifteenAcrossRestart(t *testing.T) {
	for _, feed := range []bool{true, false} {
		t.Run(fmt.Sprint(feed), func(t *testing.T) {
			s := newFriendCareFixture(t, 40, func(_ string, request map[string]any) (any, error) {
				friend, _ := request["friend_uin"].(string)
				value := 100
				if friend == "2000020" {
					value = 10
				}
				return friendCareTestProfile(friend, value), nil
			})
			if _, found, err := pickFriendCareFixture(s, feed, nil); err != nil || found {
				t.Fatalf("first batch: found=%v err=%v", found, err)
			}
			s = NewScheduler(s.db, s.client, s.log)
			candidate, found, err := pickFriendCareFixture(s, feed, nil)
			if err != nil || !found || candidate.friendQQ != "2000020" {
				t.Fatalf("second batch: candidate=%+v found=%v err=%v", candidate, found, err)
			}
		})
	}
}

func TestFriendCareChecksAllFourHundredWithoutSuccessLogs(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	s := newFriendCareFixture(t, 400, func(_ string, request map[string]any) (any, error) {
		friend, _ := request["friend_uin"].(string)
		mu.Lock()
		seen[friend]++
		mu.Unlock()
		return friendCareTestProfile(friend, 100), nil
	})
	for range 27 {
		if _, found, err := pickFriendCareFixture(s, true, nil); err != nil || found {
			t.Fatalf("found=%v err=%v", found, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 400 {
		t.Fatalf("only %d of 400 friends checked", len(seen))
	}
	for friend, count := range seen {
		if count != 1 {
			t.Fatalf("%s checked %d times before full traversal", friend, count)
		}
	}
}

func TestFriendCareQueuesAreIndependentAndHonorWhitelist(t *testing.T) {
	s := newFriendCareFixture(t, 40, func(_ string, request map[string]any) (any, error) {
		return friendCareTestProfile(request["friend_uin"].(string), 10), nil
	})
	whitelist := []string{"2000039"}
	for _, feed := range []bool{true, false} {
		candidate, found, err := pickFriendCareFixture(s, feed, whitelist)
		if err != nil || !found || candidate.friendQQ != "2000039" {
			t.Fatalf("whitelist/independent action: candidate=%+v found=%v err=%v", candidate, found, err)
		}
	}
}

func TestFriendCareUnknownStatusDoesNotTriggerActionOrDailySkip(t *testing.T) {
	s := newFriendCareFixture(t, 1, func(_ string, _ map[string]any) (any, error) {
		return nil, errors.New("errorCode=135004 temporarily unavailable")
	})
	if _, found, err := pickFriendCareFixture(s, true, nil); err != nil || found {
		t.Fatalf("unknown state: found=%v err=%v", found, err)
	}
	var failures, after int64
	if err := s.db.QueryRow(`SELECT failures, retry_after FROM pet_friend_checks WHERE kind='feed_friend'`).Scan(&failures, &after); err != nil {
		t.Fatal(err)
	}
	if failures != 1 || after < time.Now().Add(50*time.Second).Unix() {
		t.Fatalf("missing temporary backoff: failures=%d retry=%d", failures, after)
	}
}

func TestFriendPetSyncFailureDoesNotStarveLaterFriends(t *testing.T) {
	s := newFriendCareFixture(t, 8, func(_ string, request map[string]any) (any, error) {
		friend := request["friend_uin"].(string)
		if friend <= "2000003" {
			return nil, errors.New("errorCode=135004 temporarily unavailable")
		}
		return friendCareTestProfile(friend, 100), nil
	})
	if _, err := s.db.Exec(`UPDATE qq_friends SET pet_id = '',
		pet_checked_at = CASE WHEN friend_qq <= '2000003' THEN '' ELSE '2026-01-01T00:00:00+08:00' END`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.runFriendPetSync(context.Background(), 1, "10001")
	}
	var missing int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM qq_friends WHERE friend_qq > '2000003' AND pet_id = ''`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Fatalf("%d later friends blocked by first three failures", missing)
	}
}

func TestAutoFeedFriendDoesNotCountAlreadyFullOrBlacklistTemporaryError(t *testing.T) {
	for _, outcome := range []string{"full", "temporary", "restricted", "effective"} {
		t.Run(outcome, func(t *testing.T) {
			s := newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
				switch action {
				case "qqpet_get_other_user_pet":
					return friendCareTestProfile(request["friend_uin"].(string), 10), nil
				case "qqpet_get_feed_times_info":
					return map[string]any{"response": map[string]any{"food_inventory": []any{map[string]any{"food_id": "food1", "balance": 100}}}}, nil
				case "friend.feed":
					switch outcome {
					case "full":
						return map[string]any{"submitted": true, "effect_verified": false}, nil
					case "temporary":
						return nil, errors.New("errorCode=135004 temporary")
					case "restricted":
						return nil, errors.New("errorCode=135080 restricted")
					default:
						return map[string]any{"submitted": true, "effect_verified": true}, nil
					}
				default:
					return nil, fmt.Errorf("unexpected action %s", action)
				}
			})
			s.petIDCache.Store(int64(10001), "own-pet")
			s.runAutoFeedFriend(context.Background(), 1, "10001", Config{
				AutoFeedFriendEnabled: true, AutoFeedFriendThreshold: 30, AutoFeedFriendFoodID: "food1",
			})
			var count, skipped int
			if err := s.db.QueryRow(`SELECT auto_feed_friend_daily_count FROM pet_auto_control_configs WHERE qq_binding_id = 1`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			want := 0
			if outcome == "effective" {
				want = 1
			}
			if count != want {
				t.Fatalf("daily count=%d want %d", count, want)
			}
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM pet_auto_control_logs WHERE message = ?`, msgFeedFriendSkipped).Scan(&skipped); err != nil {
				t.Fatal(err)
			}
			if skipped != 0 {
				t.Fatal("temporary/unknown error blacklisted friend for whole day")
			}
			if outcome == "restricted" {
				var enabled int
				if err := s.db.QueryRow(`SELECT auto_feed_friend_enabled + auto_bathe_friend_enabled FROM pet_auto_control_configs WHERE qq_binding_id = 1`).Scan(&enabled); err != nil {
					t.Fatal(err)
				}
				if enabled != 0 {
					t.Fatal("game restriction did not pause related actions")
				}
			}
		})
	}
}

func TestFriendCareMissingMetricIsNotReadAsZero(t *testing.T) {
	raw := json.RawMessage(`{"data":{"response":{"pet":{"field_101":"pet1","field_5":{"field_4":{
		"hunger":{"field_6":3},"clean":{"field_6":5,"field_3":100}}}}}}}`)
	_, _, _, hunger, clean := parseCareState(raw)
	if hunger || !clean {
		t.Fatalf("missing value treated as zero: hunger known=%v clean known=%v", hunger, clean)
	}
}
