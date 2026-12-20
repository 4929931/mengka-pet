package autocontrol

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

const testWorkPool = `{"v":1,"mode":"pool","allow":["2000001","2000002"],"deny":["2000001"],"friend":""}`

func TestWorkHirePolicyPoolAndDenyList(t *testing.T) {
	db := activityGuardFixture(t)
	if _, err := db.Exec(`INSERT INTO qq_friends(qq_binding_id, friend_qq, has_pet, pet_id, hire_seconds_date, hire_seconds_today) VALUES
		(1,'2000001',1,'a','',0),(1,'2000002',1,'b','',0),(1,'10001',1,'self','',0),
		(1,'bad',1,'c','',0),(1,'2854001',1,'d','',0),(1,'2000003',0,'e','',0),
		(1,'2000004',1,'','',0),(1,'2000005',1,'f',?,14400),(2,'2000006',1,'g','',0)`, timeutil.Current().Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ raw, want string }{
		{"2000001", "2000001"},
		{"2000006", ""},
		{testWorkPool, "2000002"},
		{`{"v":1,"mode":"specified","friend":"2000001","deny":["2000001"]}`, ""},
		{`{"v":1,"mode":"random","deny":["2000001"]}`, "2000002"},
		{`{"v":1,"mode":"random","deny":["2000001","2000002"]}`, ""},
		{`{"v":1,"mode":"pool","allow":[]}`, ""},
		{`{"v":1,"mode":"pool","allow":["2854001","2000004","2000005"]}`, ""},
	} {
		policy, err := parseHirePolicy("specified", tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		target, err := policy.draw(context.Background(), db, 1, 10001, "my-pet")
		if err != nil || target.UIN != tc.want {
			t.Fatalf("rule %q gave %+v, want %s; err=%v", tc.raw, target, tc.want, err)
		}
	}
	for _, raw := range []string{`{"v":2,"mode":"random"}`, `{"v":1,"mode":"random","deny":null}`, `{"v":1,"mode":"pool","allow":["bad"]}`, "???", ""} {
		if _, err := parseHirePolicy("specified", raw); err == nil {
			t.Fatalf("malformed policy accepted: %q", raw)
		}
	}
}

func TestManualAndAutomaticWorkUseSameHireRules(t *testing.T) {
	for _, tc := range []struct {
		name, mode, raw string
		auto, legacy    bool
		probes          int
		starts          []string
	}{
		{"explicit_solo", "none", "", true, true, 0, []string{""}},
		{"automatic_pool", "specified", testWorkPool, true, false, 1, []string{"2000002"}},
		{"manual_pool", "specified", testWorkPool, false, false, 1, []string{"2000002"}},
		{"empty", "specified", `{"v":1,"mode":"pool","allow":[]}`, false, false, 0, []string{""}},
		{"busy", "specified", `{"v":1,"mode":"pool","allow":["2000001","2000002"]}`, true, false, 1, []string{""}},
		{"probe_error", "random", "", false, false, 1, []string{""}},
		{"rejected", "specified", testWorkPool, false, false, 1, []string{"2000002", ""}},
		{"auto_rejected", "specified", testWorkPool, true, false, 1, []string{"2000002", ""}},
		{"unknown", "specified", "2000001", false, false, 1, []string{"2000001"}},
		{"reject_best", "random", "", false, false, 1, []string{"2000002", "2000001"}},
		{"missing_best", "random", "", false, false, 1, []string{"2000002", "2000001"}},
		{"auto_missing_best", "random", "", true, false, 1, []string{"2000002", "2000001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var mu sync.Mutex
			var probes int
			var starts []string
			s := newFriendCareFixture(t, 2, func(action string, request map[string]any) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				switch action {
				case "get_bot_list":
					return []any{map[string]any{"self_id": 10001, "status": 1, "protocol": map[string]any{"id": 1}}}, nil
				case "qqpet_get_pet_story_status", "qqpet_get_pet_status":
					return map[string]any{"state_code": 0, "remaining_seconds": 0, "activity": "idle", "story_id": "", "left_seconds": 0}, nil
				case "send_packet":
					if request["cmd"] == "OidbSvcTrpcTcp.0x975e_1" {
						qq := hireStartTestQQ(request)
						starts = append(starts, qq)
						if (tc.name == "missing_best" || tc.name == "auto_missing_best") && qq == "2000002" {
							return nil, errors.New("OIDB errorCode=1000100")
						}
						if tc.name == "rejected" || tc.name == "auto_rejected" || (tc.name == "reject_best" && qq == "2000002") {
							return nil, errors.New("errorCode=135062 friend unavailable")
						}
						if tc.name == "unknown" {
							return nil, context.DeadlineExceeded
						}
						return hireStartTestReply(qq), nil
					}
					probes++
					if tc.name == "busy" {
						return hireRankingTestReply([]hireRankTestItem{{"2000001", 20, 40}, {"2000002", 20, 38}}), nil
					}
					if tc.name == "probe_error" {
						return nil, errors.New("probe failed")
					}
					return hireRankingTestReply([]hireRankTestItem{{"2000001", 10, 33}, {"2000002", 10, 38}}), nil
				case "qqpet_get_other_user_pet":
					return friendCareTestProfile(request["friend_uin"].(string), 100), nil
				case "activity.start":
					qq, _ := request["friend_id"].(string)
					starts = append(starts, qq)
					if (tc.name == "missing_best" || tc.name == "auto_missing_best") && qq == "2000002" {
						return nil, errors.New("OIDB errorCode=1000100")
					}
					if qq != "" && (tc.name == "rejected" || tc.name == "auto_rejected" || (tc.name == "reject_best" && qq == "2000002")) {
						return nil, errors.New("errorCode=135062 friend unavailable")
					}
					if tc.name == "unknown" {
						return nil, context.DeadlineExceeded
					}
					return map[string]any{"submitted": true, "story_id": "6400-work", "duration_seconds": 600}, nil
				case "activity.encourage":
					return map[string]any{"submitted": true}, nil
				default:
					t.Errorf("unexpected action %s", action)
					return nil, fmt.Errorf("unexpected action %s", action)
				}
			})
			if tc.auto {
				cfg := guardConfig(t, s.db, 1)
				cfg.Enabled, cfg.AutoHireEnabled = true, tc.legacy
				cfg.AutoPokeInterval, cfg.AutoFeedFriendInterval, cfg.AutoBatheFriendInterval = 10, 60, 60
				cfg.Plan = []PlanItem{{ID: "work~s0000", Activity: "work", ControlMode: "count", Count: 1, WorkOption: "job",
					WorkSubEventType: i64p(123), WorkHireMode: tc.mode, WorkHireFriendQQ: tc.raw}}
				if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
					t.Fatal(err)
				}
				s.petIDCache.Store(int64(10001), "pet1")
				warmGroupedBotCache(t, s)
				s.UseTaskGroups(&taskgroups.Engine{})
				s.workers[1] = &bindingWorker{}
				s.runBinding(ctx, 1, "10001")
				if saved := guardConfig(t, s.db, 1).Plan[0]; saved.WorkHireMode != tc.mode || saved.WorkHireFriendQQ != tc.raw {
					t.Fatalf("plan lost hire policy: %+v", saved)
				}
			} else {
				_, err := StartManualWork(ctx, s.db, s.client, 1, 10001, "pet1", "job", 123, tc.mode, tc.raw)
				if (err != nil) != (tc.name == "unknown") {
					t.Fatalf("manual start error = %v", err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.name == "auto_missing_best" || tc.name == "auto_rejected" {
				code := "135062"
				if tc.name == "auto_missing_best" {
					code = "1000100"
				}
				var count int
				if err := s.db.QueryRow(`SELECT count(*) FROM pet_auto_control_logs WHERE qq_binding_id=1 AND action='hire_check' AND option_name='2000002' AND success=0 AND message LIKE '%38%' AND details LIKE ?`, "%"+code+"%").Scan(&count); err != nil || count != 1 {
					t.Fatalf("candidate rejection must be visible with bonus and error code: count=%d err=%v", count, err)
				}
			}
			if probes != tc.probes || !reflect.DeepEqual(starts, tc.starts) {
				t.Fatalf("got %d probes and starts %q, want %d and %q", probes, starts, tc.probes, tc.starts)
			}
			var hired int
			if err := s.db.QueryRow("SELECT sum(hire_seconds_today) FROM qq_friends WHERE qq_binding_id=1").Scan(&hired); err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.starts[len(tc.starts)-1] != "" && tc.name != "unknown" {
				want = 600
			}
			if hired != want {
				t.Fatalf("hired seconds = %d, want %d", hired, want)
			}
		})
	}
}
