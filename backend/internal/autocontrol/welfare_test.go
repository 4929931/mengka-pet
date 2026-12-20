package autocontrol

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qq-pet/backend/internal/timeutil"
)

func newWelfareFixture(t *testing.T, handle func(string, map[string]any) (any, error)) *Scheduler {
	t.Helper()
	s := newFriendCareFixture(t, 0, func(action string, request map[string]any) (any, error) {
		if action == "get_bot_list" {
			return json.RawMessage(`[{"self_id":10001,"status":1,"protocol":{"id":1}}]`), nil
		}
		return handle(action, request)
	})
	if _, err := s.db.Exec(`UPDATE pet_auto_control_configs SET auto_feed_friend_enabled=0,auto_bathe_friend_enabled=0;
        INSERT INTO qq_bindings(id,qq_number) VALUES (2,'10002')`); err != nil {
		t.Fatal(err)
	}
	s.client.StartBotCache(t.Context())
	deadline := time.Now().Add(2 * time.Second)
	for !s.client.BotCacheReady() {
		if time.Now().After(deadline) {
			t.Fatal("mock bot cache unavailable")
		}
		time.Sleep(time.Millisecond)
	}
	return s
}

func welfareItemAt(t *testing.T, s *Scheduler, id int64, key string, now time.Time) WelfareItem {
	t.Helper()
	cfg, err := LoadConfig(t.Context(), s.db, id)
	if err != nil {
		t.Fatal(err)
	}
	state, err := loadWelfareAt(t.Context(), s.db, id, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range state.Items {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("missing task %s", key)
	return WelfareItem{}
}

func TestWelfareIndependentSwitchAndMidnight(t *testing.T) {

	ctx := t.Context()
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES (1,'10001'),(2,'10002')`); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{db: db}
	if err := SaveWelfareSwitch(ctx, db, 1, "daily_cookie", true); err != nil {
		t.Fatal(err)
	}
	settings, err := LoadConfig(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveConfigSettings(ctx, db, 1, settings); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(ctx, db, 1)
	if err != nil || cfg.Enabled || !HasAnyIndependentFeature(cfg) {
		t.Fatalf("welfare worker not restored: %v", err)
	}
	if err := SaveSwitch(ctx, db, 1, "auto_daily_share_enabled", true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE pet_auto_control_configs SET auto_daily_share_last_run_at='2026-01-01T15:55:00Z' WHERE qq_binding_id=1;
        UPDATE pet_daily_welfare SET run_date='2026-01-01',last_run_at='2026-01-01T23:50:00+08:00',status='claimed' WHERE qq_binding_id=1`); err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 1, 1, 15, 59, 59, 0, time.UTC)
	after := before.Add(time.Second)
	for _, key := range []string{shareKey, "daily_cookie"} {
		if got := welfareItemAt(t, s, 1, key, before); got.Status != "claimed" || got.due(before) {
			t.Fatalf("before midnight: %+v", got)
		}
		if got := welfareItemAt(t, s, 1, key, after); got.Status != "pending" || !got.due(after) || got.LastRunAt == "" {
			t.Fatalf("after midnight: %+v", got)
		}
		if got := welfareItemAt(t, s, 2, key, before); got.Enabled || got.LastRunAt != "" || got.due(before) {
			t.Fatalf("binding leak: %+v", got)
		}
		if err := SaveWelfareSwitch(ctx, db, 1, key, false); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err = LoadConfig(ctx, db, 1)
	if err != nil || HasAnyIndependentFeature(cfg) || cfg.AutoDailyShareEnabled {
		t.Fatal("stopped tasks still active")
	}
}

func TestWelfareConcurrentTicksAndRestartNeverRepeat(t *testing.T) {

	var panelCalls, claims atomic.Int64

	s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
		switch action {
		case "qqpet_get_user_pet":
			return map[string]string{"pet_id": "123456"}, nil
		case "send_packet":
			if request["cmd"] == "OidbSvcTrpcTcp.0x9f34_1" {
				panelCalls.Add(1)
				return shareTestPanel(0x9f34, 3), nil
			}
			claims.Add(1)
			return "08edb8021000180022020803", nil
		}
		t.Errorf("unexpected action %q", action)
		return nil, errors.New("unexpected")
	})
	for _, key := range []string{shareKey, "daily_cookie"} {
		if err := SaveWelfareSwitch(t.Context(), s.db, 1, key, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE qq_bindings SET manual_offline=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	s.runWelfareTick(t.Context(), 1, "10001")
	if panelCalls.Load() != 0 || claims.Load() != 0 {
		t.Fatal("offline account ran")
	}
	if _, err := s.db.Exec(`UPDATE qq_bindings SET manual_offline=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { s.runWelfareTick(t.Context(), 1, "10001") })
	}
	wg.Wait()
	restarted := NewScheduler(s.db, s.client, s.log)
	for range 2 {
		restarted.runWelfareTick(t.Context(), 1, "10001")
	}
	for _, key := range []string{shareKey, "daily_cookie"} {
		got := welfareItemAt(t, s, 1, key, timeutil.Current())
		if got.Status != "claimed" || got.LastRunAt == "" {
			t.Errorf("result not committed: %+v", got)
		}
	}
	cfg, err := LoadConfig(t.Context(), s.db, 1)
	if err != nil || cfg.AutoDailyShareLastRunAt == "" || claims.Load() != 1 || panelCalls.Load() != 1 {
		t.Fatalf("share=%d, food=%d, err=%v", panelCalls.Load(), claims.Load(), err)
	}
}

func TestWelfareDailyEntryCookieWithoutWorker(t *testing.T) {

	for _, tc := range []struct {
		name, receipt, status, message string
	}{
		{"awarded", "08edb8021000180022020803", "claimed", "当前库存 3"},
		{"zero stock", "08edb8021000180022020800", "claimed", "当前库存 0"},
		{"already", "08edb802100018002200", "claimed", "今日已领取"},
		{"missing stock", "08edb8021000180022021003", "unknown", "结果未确认"},
		{"wrong service", "080110001800", "unknown", "结果未确认"},
		{"rejected", "08edb802100018012200", "unknown", "结果未确认"},
		{"truncated", "08edb8021000180022030803", "unknown", "结果未确认"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s := newWelfareFixture(t, func(action string, params map[string]any) (any, error) {
				switch action {
				case "qqpet_get_user_pet":
					return map[string]string{"pet_id": "123456"}, nil
				case "send_packet":
					calls.Add(1)
					if params["cmd"] != "OidbSvcTrpcTcp.0x9c6d_0" ||
						params["data"] != "08edb8021000220b0a06313233343536a00602" ||
						params["self_id"] != float64(10001) || params["protocol_id"] != float64(1) || params["rsp"] != true {
						t.Errorf("wrong request: %+v", params)
					}
					return tc.receipt, nil
				default:
					return nil, fmt.Errorf("unexpected bot action: %s", action)
				}
			})
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, dailyCookieKey, true); err != nil {
				t.Fatal(err)
			}
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, adMilkKey, true); err != nil {
				t.Fatalf("remote task without worker: %v", err)
			}
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, adMilkKey, false); err != nil {
				t.Fatal(err)
			}
			s.runWelfareTick(t.Context(), 1, "10001")
			item := welfareItemAt(t, s, 1, dailyCookieKey, timeutil.Current())
			if !item.Available || item.Status != tc.status || !strings.Contains(item.Message, tc.message) {
				t.Fatalf("cookie result: %+v", item)
			}
			restarted := NewScheduler(s.db, s.client, s.log)
			restarted.runWelfareTick(t.Context(), 1, "10001")
			if got := calls.Load(); got != 1 {
				t.Fatalf("sent %d claim requests", got)
			}
		})
	}
}

func TestManualWelfareKeepsSwitchOffAndDeduplicates(t *testing.T) {
	var calls atomic.Int32
	s := newWelfareFixture(t, func(action string, _ map[string]any) (any, error) {
		switch action {
		case "qqpet_get_user_pet":
			return map[string]string{"pet_id": "123456"}, nil
		case "send_packet":
			calls.Add(1)
			return "08edb8021000180022020803", nil
		default:
			return nil, fmt.Errorf("unexpected bot action: %s", action)
		}
	})
	for range 2 {
		if _, err := s.RunWelfareOnce(t.Context(), 1, "10001", dailyCookieKey); err != nil {
			t.Fatal(err)
		}
		item := welfareItemAt(t, s, 1, dailyCookieKey, timeutil.Current())
		if item.Status != "claimed" || item.Enabled {
			t.Fatalf("manual claim changed the automatic switch or lost the receipt: %+v", item)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("sent %d claim requests", got)
	}
}

func TestWelfareFreeMilkWithoutWorker(t *testing.T) {

	const panelCmd = "OidbSvcTrpcTcp.0x9e9c_1"
	const claimCmd = "MQUpdateSvc_com_qq_vip.web.OidbSvcTrpcJsapiTcp.0x9377_0"
	const eligible = "089cbd02100122110a0f08914e3a0474657374480150005801"
	const already = "089cbd02100122070a0508914e4802"
	for _, tc := range []struct {
		name, panel, after, status string
		disable                    bool
		wantReads, wantWrites      int32
	}{
		{"eligible", eligible, already, "claimed", false, 2, 1},
		{"confirmed receipt", eligible, "", "claimed", false, 1, 1},
		{"already claimed", already, "", "claimed", false, 1, 0},
		{"no allowance", "089cbd02100122110a0f08914e3a0474657374480150005800", "", "waiting", false, 1, 0},
		{"malformed", "089cbd02100122070a0508914e5002", "", "failed", false, 1, 0},
		{"lost confirmation", eligible, eligible, "unknown", false, 2, 1},
		{"disabled before sending", eligible, "", "idle", true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, writes atomic.Int32
			var s *Scheduler
			s = newWelfareFixture(t, func(action string, params map[string]any) (any, error) {
				if action == "qqpet_get_user_pet" {
					return map[string]string{"pet_id": "123456"}, nil
				}
				if action != "send_packet" || params["rsp"] != true || params["self_id"] != float64(10001) {
					return nil, fmt.Errorf("unexpected %s request: %+v", action, params)
				}
				switch params["cmd"] {
				case panelCmd:
					if params["data"] != "089cbd02100122080a06313233343536" {
						t.Errorf("wrong panel packet: %+v", params)
					}
					if reads.Add(1) > 1 {
						return tc.after, nil
					}
					if tc.disable {
						if err := SaveWelfareSwitch(t.Context(), s.db, 1, freeMilkKey, false); err != nil {
							t.Error(err)
						}
					}
					return tc.panel, nil
				case claimCmd:
					writes.Add(1)
					if tc.name == "confirmed receipt" {
						return "180022297b22436f6465223a302c2244617461223a7b2262696c6c5f6e6f223a224c4f43414c4f4e4c59227d7d", nil
					}
					return "", nil
				default:
					return nil, fmt.Errorf("unexpected packet: %v", params["cmd"])
				}
			})
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, freeMilkKey, true); err != nil {
				t.Fatal(err)
			}
			s.runWelfareTick(t.Context(), 1, "10001")
			item := welfareItemAt(t, s, 1, freeMilkKey, timeutil.Current())
			if !item.Available || item.Status != tc.status {
				t.Fatalf("milk result: %+v", item)
			}
			restarted := NewScheduler(s.db, s.client, s.log)
			restarted.runWelfareTick(t.Context(), 1, "10001")
			if reads.Load() != tc.wantReads || writes.Load() != tc.wantWrites {
				t.Fatalf("sent %d reads and %d claims", reads.Load(), writes.Load())
			}
		})
	}
}

func TestManualAdMilkReadsOwnGiftWithoutClaiming(t *testing.T) {

	for _, tc := range []struct {
		name, status, message string
		entry                 []byte
	}{
		{"eligible", "waiting", "广告高钙奶（3 杯）可领取，请在 QQ 宠物内观看广告", []byte{0x48, 1, 0x58, 1}},
		{"claimed", "claimed", "广告高钙奶（3 杯）今日已领取", []byte{0x48, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			s := newWelfareFixture(t, func(action string, params map[string]any) (any, error) {
				if action == "qqpet_get_user_pet" {
					return map[string]string{"pet_id": "123456"}, nil
				}
				if action != "send_packet" || params["cmd"] != "OidbSvcTrpcTcp.0x9e9c_1" {
					return nil, fmt.Errorf("unexpected action %s", action)
				}
				reads.Add(1)
				free := append(binary.AppendUvarint([]byte{8}, 10001), 0x48, 2)
				ad := append(binary.AppendUvarint([]byte{8}, 10002), tc.entry...)
				ad = append(ad, shareTestText(2, "高钙奶 x 3")...)
				panel := append(shareTestText(1, string(free)), shareTestText(1, string(ad))...)
				return shareTestPacket(0x9e9c, panel), nil
			})
			if _, err := s.db.Exec(`INSERT INTO pet_daily_welfare (qq_binding_id, task, enabled) VALUES (1, ?, 1)`, adMilkKey); err != nil {
				t.Fatal(err)
			}
			result := s.checkAdMilk(t.Context(), 1, 10001)
			if result.status != tc.status || !strings.Contains(result.message, tc.message) || reads.Load() != 1 {
				t.Fatalf("result %+v, reads %d", result, reads.Load())
			}
			item := welfareItemAt(t, s, 1, adMilkKey, timeutil.Current())
			if !item.Available || item.CanCheck || !item.Enabled {
				t.Fatalf("native task unavailable: %+v", item)
			}

		})
	}
}

func shareTestText(field byte, text string) []byte {
	return append(binary.AppendUvarint([]byte{field<<3 | 2}, uint64(len(text))), text...)
}

func shareTestPacket(service uint64, body []byte) string {
	packet := binary.AppendUvarint([]byte{8}, service)
	return hex.EncodeToString(append(append(packet, 0x10, 1, 0x18, 0), shareTestText(4, string(body))...))
}

func shareTestPanel(service uint64, status byte) string {
	panel := shareTestText(1, "panel-key")
	panel = append(panel, shareTestText(4, string([]byte{8, status}))...)
	return shareTestPacket(service, shareTestText(1, string(panel)))
}

func TestWelfareShareRequiresReceipt(t *testing.T) {
	for _, tc := range []struct {
		status       byte
		reportStatus byte
		sendFails    bool
		expected     string
		actions      string
	}{
		{0, 0, true, "unknown", "0x9f34_1,0x9ef4_1,send_friend_msg"},
		{0, 1, false, "claimed", "0x9f34_1,0x9ef4_1,send_friend_msg,0x9ef5_1,0x9ef6_1,0x9f34_1"},
		{0, 0, false, "unknown", "0x9f34_1,0x9ef4_1,send_friend_msg,0x9ef5_1"},
		{1, 0, false, "claimed", "0x9f34_1,0x9ef6_1,0x9f34_1"},
		{2, 0, false, "waiting", "0x9f34_1"},
		{3, 0, false, "claimed", "0x9f34_1"},
	} {
		t.Run(fmt.Sprintf("%d-%s-%t", tc.status, tc.expected, tc.sendFails), func(t *testing.T) {
			var mu sync.Mutex
			var actions []string
			claimed := false
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				if action == "send_packet" {
					command, _ := request["cmd"].(string)
					action = strings.TrimPrefix(command, "OidbSvcTrpcTcp.")
				}
				actions = append(actions, action)
				switch action {
				case "0x9f34_1":
					if claimed {
						return shareTestPanel(0x9f34, 3), nil
					}
					return shareTestPanel(0x9f34, tc.status), nil
				case "0x9ef6_1":
					encoded, _ := request["data"].(string)
					raw, _ := hex.DecodeString(encoded)
					if len(bagTestField(raw, 4)) != 0 {
						t.Error("claim request must have an empty body")
					}
					claimed = true
					return shareTestPacket(0x9ef6, nil), nil
				case "0x9ef4_1":
					body := shareTestText(2, `{"app":"test-share","meta":{}}`)
					body = append(body, shareTestText(3, "report-token")...)
					return shareTestPacket(0x9ef4, body), nil
				case "send_friend_msg":
					if request["self_id"] != request["user_id"] {
						t.Error("share target must be the same QQ")
					}
					if tc.sendFails {
						return nil, errors.New("send failed")
					}
					return map[string]any{"message_id": 42}, nil
				case "0x9ef5_1":
					expected := append(shareTestText(1, "report-token"), shareTestText(2, "10001")...)
					expected = append(expected, 0x20, 1)
					if encoded, _ := request["data"].(string); !strings.HasSuffix(encoded, hex.EncodeToString(expected)) {
						t.Error("wrong share token or target")
					}
					return shareTestPanel(0x9ef5, tc.reportStatus), nil
				}
				return nil, errors.New("unexpected action")
			})
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, shareKey, true); err != nil {
				t.Fatal(err)
			}
			s.runWelfareTick(t.Context(), 1, "10001")
			s.runWelfareTick(t.Context(), 1, "10001")
			got := welfareItemAt(t, s, 1, shareKey, timeutil.Current())
			mu.Lock()
			defer mu.Unlock()
			if got.Status != tc.expected || strings.Join(actions, ",") != tc.actions || got.due(timeutil.Current()) {
				t.Fatalf("got %+v; actions=%v", got, actions)
			}
		})
	}
}

func TestDailyShareResumesSavedShareAndRequiresClaimConfirmation(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(fmt.Sprint(confirmed), func(t *testing.T) {
			claims := 0
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				if action != "send_packet" {
					return nil, fmt.Errorf("unexpected action %s", action)
				}
				switch request["cmd"] {
				case "OidbSvcTrpcTcp.0x9f34_1":
					if confirmed && claims > 0 {
						return shareTestPanel(0x9f34, 3), nil
					}
					return shareTestPanel(0x9f34, 1), nil
				case "OidbSvcTrpcTcp.0x9ef6_1":
					claims++
					return shareTestPacket(0x9ef6, nil), nil
				}
				return nil, errors.New("must not resend a shared card")
			})
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, shareKey, true); err != nil {
				t.Fatal(err)
			}
			_, err := s.db.Exec(`UPDATE pet_daily_welfare SET run_date=?,status='shared',last_run_at=? WHERE qq_binding_id=1 AND task=?`,
				timeutil.Current().Format("2006-01-02"), timeutil.Current().Add(-time.Minute).Format(time.RFC3339), shareKey)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s.runWelfareTick(t.Context(), 1, "10001")
			}
			got := welfareItemAt(t, s, 1, shareKey, timeutil.Current())
			want := "unknown"
			if confirmed {
				want = "claimed"
			}
			if claims != 1 || got.Status != want {
				t.Fatalf("claims=%d item=%+v", claims, got)
			}
		})
	}
}

func TestNativeMemberSubmissionAndRetryLimits(t *testing.T) {

	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			calls := 0
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x9bd4_0" {
					t.Fatalf("unexpected request %s %v", action, request["cmd"])
				}
				raw, _ := hex.DecodeString(fmt.Sprint(request["data"]))
				if len(bagTestField(raw, 4)) != 0 {
					t.Fatal("membership request must have empty body")
				}
				calls++
				if lost {
					return nil, context.DeadlineExceeded
				}
				return memberTestReply(), nil
			})
			if err := SaveWelfareSwitch(t.Context(), s.db, 1, "member_reward", true); err != nil {
				t.Fatal(err)
			}
			for range 6 {
				s.runWelfareTick(t.Context(), 1, "10001")
			}
			got := welfareItemAt(t, s, 1, "member_reward", timeutil.Current())
			if calls != 1 || got.Status != "unknown" || got.due(timeutil.Current().Add(16*time.Minute)) {
				t.Fatalf("calls=%d item=%+v", calls, got)
			}
			restarted := NewScheduler(s.db, s.client, s.log)
			restarted.runWelfareTick(t.Context(), 1, "10001")
			if calls != 1 {
				t.Fatal("restart repeated member request")
			}
		})
	}
}
func memberTestReply() string {
	reward := shareTestBytes(nil, 2, "reward")
	body := shareTestBytes(nil, 2, string(reward))
	body = shareTestBytes(body, 3, "dynamic-activity")
	packet := binary.AppendUvarint([]byte{8}, 0x9bd4)
	return hex.EncodeToString(shareTestBytes(append(packet, 16, 0), 4, string(body)))
}
func shareTestBytes(b []byte, field uint64, value string) []byte {
	b = binary.AppendUvarint(b, field<<3|2)
	b = binary.AppendUvarint(b, uint64(len(value)))
	return append(b, value...)
}

func TestWelfareWorkRequiresConfirmedWorkAndDeduplicatesEachStory(t *testing.T) {

	calls := 0
	s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
		if action == "qqpet_get_user_pet" {
			return map[string]string{"pet_id": "dynamic-pet"}, nil
		}
		if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x9874_1" {
			t.Fatalf("unexpected request %s %v", action, request["cmd"])
		}
		calls++
		raw, _ := hex.DecodeString(fmt.Sprint(request["data"]))
		story := string(bagTestField(bagTestField(raw, 4), 2))
		owner := shareTestBytes(nil, 4, "dynamic-pet")
		work := shareTestBytes(nil, 3, string(owner))
		work = append(work, 56, 100)
		flags := []byte{8, 1, 16, 11}
		offer := shareTestBytes(nil, 4, "\u770b\u89c6\u9891")
		offer = shareTestBytes(offer, 5, string(flags))
		work = shareTestBytes(work, 18, string(offer))
		detail := shareTestBytes(nil, 6, story)
		detail = binary.AppendUvarint(append(detail, 88), 6400)
		detail = shareTestBytes(detail, 16, string(work))
		body := shareTestBytes(nil, 1, string(detail))
		packet := binary.AppendUvarint([]byte{8}, 0x9874)
		return hex.EncodeToString(shareTestBytes(append(packet, 16, 1), 4, string(body))), nil
	})
	if err := SaveWelfareSwitch(t.Context(), s.db, 1, workAdKey, true); err != nil {
		t.Fatal(err)
	}
	now := timeutil.Current()
	if now.Hour() == 0 && now.Minute() == 0 {
		t.Skip("midnight boundary tested separately")
	}
	insert := func(story, activity string, at time.Time) {
		_, err := s.db.Exec(`INSERT INTO pet_auto_control_completions (qq_binding_id,story_id,activity,duration_seconds,completed_at) VALUES (1,?,?,100,?)`, story, activity, at.Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("old", "work", now.AddDate(0, 0, -1))
	insert("school", "school", now.Add(-time.Minute))
	s.runWelfareTick(t.Context(), 1, "10001")
	if calls != 0 {
		t.Fatal("ran without eligible work")
	}
	insert("6400_one", "work", now.Add(-20*time.Second))
	insert("6400_two", "work", now.Add(-15*time.Second))
	if item := welfareItemAt(t, s, 1, workAdKey, now.Add(-16*time.Second)); item.due(now) {
		t.Fatalf("premature claim %+v", item)
	}
	for range 4 {
		s.runWelfareTick(t.Context(), 1, "10001")
	}
	var completed int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM pet_work_ad_claims WHERE story_id IN ('6400_one','6400_two') AND status='claimed'`).Scan(&completed)
	if err != nil || completed != 2 || calls != 2 {
		t.Fatalf("completed=%d calls=%d err=%v", completed, calls, err)
	}
}

func TestWelfareAvailableWithoutExternalService(t *testing.T) {

	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES (1,'10001')`); err != nil {
		t.Fatal(err)
	}
	state, err := LoadWelfare(t.Context(), db, 1, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Items) != len(welfareTasks) {
		t.Fatalf("loaded %d of %d tasks", len(state.Items), len(welfareTasks))
	}
	for _, item := range state.Items {
		if !item.Available {
			t.Errorf("%s must stay independent", item.Key)
		}
	}
	if err := SaveWelfareSwitch(t.Context(), db, 1, "unknown", true); !errors.Is(err, ErrUnknownSwitch) {
		t.Errorf("unexpected result for unknown task: %v", err)
	}
}

func TestNativeMemberDisabledSwitchDoesNotSend(t *testing.T) {

	s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
		t.Errorf("disabled switch sent %s", action)
		return nil, nil
	})
	for _, on := range []bool{true, false} {
		if err := SaveWelfareSwitch(t.Context(), s.db, 1, "member_reward", on); err != nil {
			t.Fatal(err)
		}
	}
	s.runWelfareTick(t.Context(), 1, "10001")
}

func TestRegisteredWelfareIsNative(t *testing.T) {
	for _, task := range welfareTasks {
		if !nativeWelfare(task.key) {
			t.Errorf("missing local handler for %q", task.key)
		}
	}
	if nativeWelfare("unknown") {
		t.Fatal("unexpected task accepted")
	}
}

func TestWelfareClockPerBinding(t *testing.T) {
	ctx := t.Context()
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec("INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001'),(2,'10002')"); err != nil {
		t.Fatal(err)
	}
	if SaveWelfareTime(ctx, db, 1, "24:01") == nil {
		t.Fatal("invalid time")
	}
	if err := SaveWelfareTime(ctx, db, 1, "07:45"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{1: "07:45", 2: "08:00"} {
		st, err := LoadWelfare(ctx, db, id, Config{})
		if err != nil || st.RunTime != want {
			t.Fatal(st.RunTime, err)
		}
	}
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	if due, d := welfareWindow(now, "08:00"); !due || d != 24*time.Hour {
		t.Fatal(due, d)
	}
	if due, d := welfareWindow(now, "09:30"); due || d != 90*time.Minute {
		t.Fatal(due, d)
	}
}
