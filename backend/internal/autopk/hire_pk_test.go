package autopk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

type hirePKMock struct {
	Client
	actions         []string
	startErr        error
	startErrors     map[string]error
	started         []string
	ready           bool
	powerErr        error
	opponents       []mokant.HirePKPet
	previewErrors   map[string]error
	previewed       []string
	startedOpponent string
	friends         []mokant.HirePKPet
}

func (m *hirePKMock) CachedBotStatus(int64) (int, time.Time, bool) {
	return 1, timeutil.Current(), true
}
func (m *hirePKMock) GetPetPKStatus(context.Context, int64, string, string) (json.RawMessage, error) {
	return json.RawMessage(`{"pk_battle":{}}`), nil
}
func (m *hirePKMock) GetPetPKPower(context.Context, int64, string) (json.RawMessage, error) {
	return json.RawMessage(`{"power":2000,"dominant_type":1}`), m.powerErr
}

func (m *hirePKMock) GetHirePKFriends(context.Context, int64) ([]mokant.HirePKPet, error) {
	if m.friends != nil {
		return m.friends, nil
	}
	return []mokant.HirePKPet{{QQ: "20002", PetID: "guard", Price: 300}}, nil
}

func TestHirePKCountsPerFriendAcrossRestart(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 10)
	ctx := context.Background()
	m.friends = []mokant.HirePKPet{{QQ: "20002", PetID: "guard", Price: 300}, {QQ: "40004", PetID: "guard2", Price: 250}}
	for _, friend := range []string{"20002", "40004"} {
		cfg.HirePKFriendQQ = friend
		if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			s = NewScheduler(s.db, m, slog.Default())
			s.runHirePK(ctx, 1, 10001, "own", cfg)
		}
		p, err := selectedHirePKProgress(ctx, s.db, 1, friend)
		if err != nil || p.Completed != 5 || p.Attempts != 5 || p.Phase != "idle" {
			t.Fatalf("friend %s: %+v %v", friend, p, err)
		}
	}
	cfg.HirePKFriendQQ = "20002"
	if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	s.runHirePK(ctx, 1, 10001, "own", cfg)
	state, err := LoadState(ctx, s.db, 1)
	if err != nil || state.HirePK.FriendQQ != "20002" || state.HirePK.Completed != 5 || len(m.actions) != 40 {
		t.Fatalf("switch back: %+v actions=%v err=%v", state.HirePK, m.actions, err)
	}
}

func TestHirePKSwitchFriendOnlyAfterSafeOutcome(t *testing.T) {
	for _, tc := range []struct {
		phase, message string
		allowed        bool
	}{
		{"idle", "", true},
		{"blocked", "被雇次数已达上限（错误码 135076）", true},
		{"blocked", "扣费结果未确认", false},
		{"fighting", "对局进行中", false},
	} {
		t.Run(tc.phase+tc.message, func(t *testing.T) {
			s, _, _ := hirePKTestScheduler(t, 0)
			ctx := context.Background()
			p := &HirePKProgress{Day: timeutil.Current().Format("2006-01-02"), FriendQQ: "20002", Completed: 4, Attempts: 6, Phase: tc.phase, Message: tc.message}
			if err := s.saveHirePK(ctx, 1, p); err != nil {
				t.Fatal(err)
			}
			next, err := selectedHirePKProgress(ctx, s.db, 1, "40004")
			if err != nil {
				t.Fatal(err)
			}
			if tc.allowed {
				if next.FriendQQ != "40004" || next.Completed != 0 || next.Attempts != 0 {
					t.Fatalf("new friend: %+v", next)
				}
				if err := s.saveHirePK(ctx, 1, next); err != nil {
					t.Fatal(err)
				}
				old, err := selectedHirePKProgress(ctx, s.db, 1, "20002")
				if err != nil || old.Completed != 4 || old.Attempts != 6 || old.Phase != tc.phase {
					t.Fatalf("old friend: %+v %v", old, err)
				}
			} else if next.FriendQQ != "20002" || next.Phase != tc.phase {
				t.Fatalf("unsafe switch: %+v", next)
			}
		})
	}
}
func (m *hirePKMock) GetHirePKOpponents(context.Context, int64) ([]mokant.HirePKPet, error) {
	if m.opponents != nil {
		return m.opponents, nil
	}
	return []mokant.HirePKPet{{QQ: "30003", PetID: "opponent"}, {QQ: "50005", PetID: "opponent2"}, {QQ: "60006", PetID: "opponent3"}, {QQ: "70007", PetID: "opponent4"}}, nil
}
func (m *hirePKMock) PreviewHirePK(_ context.Context, _ int64, _ string, opponent mokant.HirePKPet, _ mokant.HirePKPet) (int64, error) {
	m.previewed = append(m.previewed, opponent.PetID)
	return 300, m.previewErrors[opponent.PetID]
}
func (m *hirePKMock) StartHirePK(_ context.Context, _ int64, _ string, opponent mokant.HirePKPet, _ mokant.HirePKPet) (string, error) {
	m.startedOpponent = opponent.PetID
	m.started = append(m.started, opponent.PetID)
	m.actions = append(m.actions, "start")
	if err := m.startErrors[opponent.PetID]; err != nil {
		return "", err
	}
	return "6900_test", m.startErr
}
func (m *hirePKMock) HirePKReady(context.Context, int64, string, string) (bool, error) {
	return m.ready, nil
}
func (m *hirePKMock) SettleHirePK(context.Context, int64, string, string) (string, error) {
	m.actions = append(m.actions, "settle")
	return "", nil
}
func (m *hirePKMock) CloseHirePK(context.Context, int64, string, string) error {
	m.actions = append(m.actions, "close")
	return nil
}
func (m *hirePKMock) ReleaseHirePK(context.Context, int64, string, string) error {
	m.actions = append(m.actions, "release")
	return nil
}

func hirePKTestScheduler(t *testing.T, settlements int) (*Scheduler, *hirePKMock, Config) {
	t.Helper()
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001');
		INSERT INTO pet_profiles(qq_binding_id,pet_id,pk_power) VALUES(1,'own',1000);
		INSERT INTO pet_auto_pk_states(qq_binding_id,running) VALUES(1,1)`); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(context.Background(), db, 1)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Enabled = true
	cfg.StartTime = "00:00"
	cfg.HirePKEnabled = true
	cfg.HirePKFriendQQ = "20002"
	if err = SaveConfig(context.Background(), db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < settlements; i++ {
		if _, err = db.Exec(`INSERT INTO pet_auto_pk_logs(qq_binding_id,action,success,created_at)
			VALUES(1,'start',1,?),(1,'settle',1,?)`, timeutil.Now(), timeutil.Now()); err != nil {
			t.Fatal(err)
		}
	}
	m := &hirePKMock{ready: true}
	return NewScheduler(db, m, slog.Default()), m, cfg
}

func TestHirePKSkipsRestrictedOpponent(t *testing.T) {
	for _, allRestricted := range []bool{false, true} {
		t.Run(fmt.Sprint(allRestricted), func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, 0)
			m.opponents = []mokant.HirePKPet{{QQ: "30003", PetID: "first"}, {QQ: "40004", PetID: "second"}}
			m.previewErrors = map[string]error{"first": errors.New("今天已经 PK 过了，明天再来吧（当前剩余 0 次）")}
			if allRestricted {
				m.previewErrors["second"] = m.previewErrors["first"]
			}
			s.runHirePK(context.Background(), 1, 10001, "own", cfg)
			if !reflect.DeepEqual(m.previewed, []string{"first", "second"}) {
				t.Fatalf("previewed %v", m.previewed)
			}
			p, err := loadHirePKProgress(context.Background(), s.db, 1)
			if err != nil || p == nil {
				t.Fatalf("progress %v, error %v", p, err)
			}
			if allRestricted {
				if len(m.actions) != 0 || p.Attempts != 0 || p.Phase != "idle" {
					t.Fatalf("restricted previews consumed a paid attempt: %+v, %v", p, m.actions)
				}
			} else if m.startedOpponent != "second" || p.Attempts != 1 || p.Phase != "fighting" {
				t.Fatalf("did not start next opponent: %+v, %v", p, m.actions)
			}
			var skips int
			if err := s.db.QueryRow(`SELECT COUNT(*) FROM pet_auto_pk_logs WHERE action='hire_pk' AND opponent_user_id='30003' AND message LIKE '%当前剩余 0 次%'`).Scan(&skips); err != nil || skips != 1 {
				t.Fatalf("missing skip reason: count %d, error %v", skips, err)
			}
		})
	}
}

func TestHirePKAfterOrdinaryPKFinishesAtAnyCount(t *testing.T) {
	for _, count := range []int{0, 1, 9, 10} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, count)
			ctx := context.Background()
			if _, err := s.db.Exec(`INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id) VALUES(1,'20002',1,'guard')`); err != nil {
				t.Fatal(err)
			}
			w := &worker{}
			tick := func() { s.runBindingWorker(ctx, 1, "10001", w) }
			if int64(count) < cfg.TargetStarts {
				// Skip only the time delay since the last ordinary match.
				w.date = timeutil.Current().Format("2006-01-02")
				w.lastStartAt = timeutil.Current().Add(-time.Hour)
				tick()
				tick()
				if w.dailyFinished || len(m.actions) > 0 {
					t.Fatal("paid start before the ordinary opponent search ended")
				}
				tick()
			}
			tick()
			if !w.dailyCompleted || !reflect.DeepEqual(m.actions, []string{"start"}) {
				t.Fatalf("ordinary count %d, worker %+v, actions %v", count, w, m.actions)
			}
		})
	}
}

func TestHirePKRejectsUnfinishedOrdinaryPK(t *testing.T) {
	for _, scenario := range []string{"inflight", "manual", "disabled", "unconfirmed", "fatigued", "pk_guard_blocked", "pk_coin_blocked", "story_terminated"} {
		t.Run(scenario, func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, 10)
			ctx, w := context.Background(), &worker{}
			switch scenario {
			case "inflight":
				w.inflight = &inflight{selfPetID: "own", storyID: "ongoing"}
			case "manual":
				w.manualBypass = true
			case "disabled":
				cfg.HirePKEnabled = false
				if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
					t.Fatal(err)
				}
			case "unconfirmed":
				s.record(1, "start", "", "", true, "ordinary PK", "")
			default:
				s.finishDaily(1, "stopped", scenario)
			}
			for i := 0; i < 4; i++ {
				s.runBindingWorker(ctx, 1, "10001", w)
			}
			if len(m.actions) != 0 {
				t.Fatalf("unexpected paid actions %v", m.actions)
			}
		})
	}
}

func TestHirePKWaitsForSuccessfulOpponentSearch(t *testing.T) {
	s, m, _ := hirePKTestScheduler(t, 0)
	if _, err := s.db.Exec(`INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id) VALUES (1,'20002',1,'guard')`); err != nil {
		t.Fatal(err)
	}
	w := &worker{}
	m.powerErr = errors.New("failed to query opponent")
	for i := 0; i < 5; i++ {
		s.runBindingWorker(context.Background(), 1, "10001", w)
	}
	if len(m.actions) > 0 || w.dailyFinished || w.rounds != 0 {
		t.Fatalf("query failure treated as exhaustion: %+v %v", w, m.actions)
	}
	m.powerErr = nil
	tick := func() { s.runBindingWorker(context.Background(), 1, "10001", w) }
	tick()
	tick()
	m.powerErr = errors.New("timeout")
	tick()
	m.powerErr = nil
	tick()
	if w.rounds != 1 || w.dailyFinished || len(m.actions) != 0 {
		t.Fatal("network timeout did not interrupt the consecutive empty searches")
	}
}

func TestHirePKManualRetryPreservesOrdinaryResult(t *testing.T) {
	for _, action := range []string{"start_unconfirmed", "pk_coin_blocked", "exhausted"} {
		t.Run(action, func(t *testing.T) {
			s, m, _ := hirePKTestScheduler(t, 0)
			s.finishDaily(1, "ordinary result", action)
			w := &worker{}
			s.workers[1] = w
			s.runManualRetry(1, "10001")
			if len(m.actions) != 0 || !w.dailyFinished || w.manualBypass {
				t.Fatalf("manual retry lost ordinary result or started a paid round: %+v %v", w, m.actions)
			}
			s.runManualRetry(1, "10001")
			s.runBindingWorker(context.Background(), 1, "10001", w)
			if action == "exhausted" {
				if !reflect.DeepEqual(m.actions, []string{"start"}) {
					t.Fatalf("expected paid phase after exhaustion, got %v", m.actions)
				}
			} else if len(m.actions) != 0 || w.dailyCompleted {
				t.Fatalf("manual retry bypassed ordinary protection: %+v %v", w, m.actions)
			}
		})
	}
}

func TestHirePKGuardRechecksSelectedFriendOnlyOnStart(t *testing.T) {
	s, _, cfg := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	if !s.hirePKAllowed(ctx, 1, "20002") {
		t.Fatal("selected friend unexpectedly denied")
	}
	cfg.HirePKFriendQQ = "40004"
	if err := SaveConfig(ctx, s.db, 1, cfg); err != nil {
		t.Fatal(err)
	}
	if s.hirePKAllowed(ctx, 1, "20002") || !s.hirePKAllowed(ctx, 1, "") {
		t.Fatal("changed selection must stop a new payment and allow previous round cleanup")
	}
}

func TestHirePKFiveOrderedCyclesPersistAcrossRestart(t *testing.T) {
	s, m, _ := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	s.finishDaily(1, "no candidates", "exhausted")
	for i := 0; i < 24; i++ {
		// A fresh scheduler each tick exercises persisted progress, not memory.
		NewScheduler(s.db, m, slog.Default()).runBinding(ctx, 1, "10001")
	}
	want := []string{}
	for i := 0; i < 5; i++ {
		want = append(want, "start", "settle", "close", "release")
	}
	if !reflect.DeepEqual(m.actions, want) {
		t.Fatalf("actions %v, want %v", m.actions, want)
	}
	p, err := loadHirePKProgress(ctx, s.db, 1)
	if err != nil || p.Completed != 5 || p.Attempts != 5 || p.Phase != "idle" {
		t.Fatalf("progress %+v, err %v", p, err)
	}
	loaded, err := LoadConfig(ctx, s.db, 1)
	if err != nil || !loaded.HirePKEnabled || loaded.HirePKFriendQQ != "20002" {
		t.Fatalf("config %+v %v", loaded, err)
	}
}
func TestHirePKWaitsForBattleBeforeSettlement(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 10)
	m.ready = false
	for i := 0; i < 5; i++ {
		s.runHirePK(context.Background(), 1, 10001, "own", cfg)
	}
	if !reflect.DeepEqual(m.actions, []string{"start"}) {
		t.Fatal(m.actions)
	}
}

func TestHirePKCompletesFiveDespitePreviousFailedAttempt(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	p := &HirePKProgress{Day: timeutil.Current().Format("2006-01-02"), Completed: 4, Attempts: 5, Phase: "idle"}
	if err := s.saveHirePK(ctx, 1, p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		s.runHirePK(ctx, 1, 10001, "own", cfg)
	}
	p, err := loadHirePKProgress(ctx, s.db, 1)
	if err != nil || p.Completed != 5 || p.Attempts != 6 || p.Phase != "idle" {
		t.Fatalf("progress %+v, err %v", p, err)
	}
	if !reflect.DeepEqual(m.actions, []string{"start", "settle", "close", "release"}) {
		t.Fatalf("must complete exactly one additional round: %v", m.actions)
	}
}

func TestHirePKGuardLimitStopsFurtherStarts(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	m.startErr = mokant.ErrHirePKGuardLimit
	for i := 0; i < 3; i++ {
		s.runHirePK(context.Background(), 1, 10001, "own", cfg)
	}
	p, err := loadHirePKProgress(context.Background(), s.db, 1)
	if err != nil || p.Phase != "blocked" || p.Completed != 0 || p.Message != "所选好友 20002 今日被雇次数已达上限，已停止今日雇佣 PK；成功完成 0/5 次（错误码 135076）" || len(m.actions) != 1 {
		t.Fatalf("progress %+v actions %v err %v", p, m.actions, err)
	}
}
func TestHirePKAmbiguousPaidStartNeverRetries(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 10)
	m.startErr = errors.New("timeout")
	for i := 0; i < 5; i++ {
		s.runHirePK(context.Background(), 1, 10001, "own", cfg)
	}
	if !reflect.DeepEqual(m.actions, []string{"start"}) {
		t.Fatal(m.actions)
	}
	p, _ := loadHirePKProgress(context.Background(), s.db, 1)
	if p.Phase != "blocked" || p.Attempts != 1 {
		t.Fatalf("%+v", p)
	}
}
func TestHirePKCrashDuringMutationNeverReplays(t *testing.T) {
	for _, phase := range []string{"starting", "settling", "closing", "releasing"} {
		t.Run(phase, func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, 10)
			ctx := context.Background()
			p := &HirePKProgress{Day: timeutil.Current().Format("2006-01-02"), Phase: phase, Attempts: 1}
			if err := s.saveHirePK(ctx, 1, p); err != nil {
				t.Fatal(err)
			}
			s.runHirePK(ctx, 1, 10001, "own", cfg)
			p, _ = loadHirePKProgress(ctx, s.db, 1)
			if len(m.actions) != 0 || p.Phase != "blocked" {
				t.Fatalf("replayed %s: %v %+v", phase, m.actions, p)
			}
		})
	}
}

func TestManualHirePKStartsAndCompletesFiveRounds(t *testing.T) {
	s, m, _ := hirePKTestScheduler(t, 0)
	w := &worker{date: timeutil.Current().Format("2006-01-02"), dailyFinished: true}
	s.workers[1] = w
	p, err := s.ExecuteHirePK(context.Background(), 1, "10001")
	if err != nil || p == nil || p.Phase != "fighting" {
		t.Fatalf("progress=%+v err=%v", p, err)
	}
	for i := 0; i < 20; i++ {
		s.runBindingWorker(context.Background(), 1, "10001", w)
	}
	p, err = loadHirePKProgress(context.Background(), s.db, 1)
	if err != nil || p.Completed != 5 || len(m.actions) != 20 {
		t.Fatalf("progress=%+v actions=%v err=%v", p, m.actions, err)
	}
}
func TestManualHirePKRejectsInflightAndDailyLimit(t *testing.T) {
	s, m, _ := hirePKTestScheduler(t, 0)
	w := &worker{inflight: &inflight{}}
	s.workers[1] = w
	if _, err := s.ExecuteHirePK(context.Background(), 1, "10001"); err == nil {
		t.Fatal("ordinary inflight accepted")
	}
	w.inflight = nil
	if err := s.saveHirePK(context.Background(), 1, &HirePKProgress{Day: timeutil.Current().Format("2006-01-02"), Phase: "idle", Completed: 5, Attempts: 6}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecuteHirePK(context.Background(), 1, "10001"); err == nil {
		t.Fatal("daily limit bypassed")
	}
	if len(m.actions) != 0 {
		t.Fatalf("unexpected paid actions: %v", m.actions)
	}
}

func TestManualHirePKRetriesWithoutReconcilingPreviousResult(t *testing.T) {
	for _, phase := range []string{"blocked", "starting", "settling", "closing", "releasing", "fighting"} {
		t.Run(phase, func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, 0)
			s.workers[1] = &worker{}
			ctx := context.Background()
			p := &HirePKProgress{Day: timeutil.Current().Format("2006-01-02"), FriendQQ: cfg.HirePKFriendQQ, Phase: phase, Completed: 2, Attempts: 3, StoryID: "old-story", Message: "扣费结果未确认"}
			if err := s.saveHirePK(ctx, 1, p); err != nil {
				t.Fatal(err)
			}
			p, err := s.ExecuteHirePK(ctx, 1, "10001")
			if err != nil || p.Phase != "fighting" || p.Completed != 2 || p.Attempts != 4 || !reflect.DeepEqual(m.actions, []string{"start"}) {
				t.Fatalf("progress=%+v actions=%v err=%v", p, m.actions, err)
			}
		})
	}
}

func TestHirePKSwitchesAfterThreeAcrossRestart(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	for i := 0; i < 24; i++ {
		NewScheduler(s.db, m, slog.Default()).runHirePK(ctx, 1, 10001, "own", cfg)
	}
	want := []string{"opponent", "opponent", "opponent", "opponent2", "opponent2"}
	if !reflect.DeepEqual(m.started, want) {
		t.Fatalf("starts=%v want=%v", m.started, want)
	}
}

func TestHirePKFailureSwitchesAndThreeConsecutiveStops(t *testing.T) {
	for _, preview := range []bool{false, true} {
		t.Run(fmt.Sprint(preview), func(t *testing.T) {
			s, m, cfg := hirePKTestScheduler(t, 0)
			ctx := context.Background()
			rejected := fmt.Errorf("%w: 135081", mokant.ErrHirePKRejected)
			failures := map[string]error{"opponent": rejected, "opponent2": rejected, "opponent3": rejected}
			if preview {
				m.previewErrors = failures
			} else {
				m.startErrors = failures
			}
			for i := 0; i < 10; i++ {
				NewScheduler(s.db, m, slog.Default()).runHirePK(ctx, 1, 10001, "own", cfg)
			}
			p, err := loadHirePKProgress(ctx, s.db, 1)
			if err != nil || p.Phase != "blocked" {
				t.Fatalf("progress=%+v error=%v", p, err)
			}
			want := []string{"opponent", "opponent2", "opponent3"}
			if !reflect.DeepEqual(m.previewed, want) {
				t.Fatalf("previews=%v", m.previewed)
			}
			if !preview && !reflect.DeepEqual(m.started, want) {
				t.Fatalf("starts=%v", m.started)
			}
			policy, err := s.loadHirePKTargets(ctx, 1, p.Day)
			if err != nil || policy.Failures != 3 {
				t.Fatalf("policy=%+v error=%v", policy, err)
			}
			// An explicit manual retry clears the streak but keeps exclusions.
			s.workers[1] = &worker{}
			if _, err := s.ExecuteHirePK(ctx, 1, "10001"); err != nil {
				t.Fatal(err)
			}
			if m.startedOpponent != "opponent4" {
				t.Fatalf("retry=%s", m.startedOpponent)
			}
		})
	}
}

func TestHirePKSuccessResetsFailureStreak(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	m.previewErrors = map[string]error{"opponent": errors.New("restricted"), "opponent2": errors.New("restricted")}
	for i := 0; i < 4; i++ {
		s.runHirePK(ctx, 1, 10001, "own", cfg)
	}
	m.previewErrors["opponent3"] = errors.New("restricted")
	s.runHirePK(ctx, 1, 10001, "own", cfg)
	if !reflect.DeepEqual(m.started, []string{"opponent3", "opponent4"}) {
		t.Fatal(m.started)
	}
}

func TestHirePKImportsPreviousStarts(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	for i := 0; i < 3; i++ {
		s.recordWithPower(1, "hire_pk", "30003", "opponent", 0, true, "第 1/5 轮雇佣 PK 已开始", "")
	}
	s.runHirePK(context.Background(), 1, 10001, "own", cfg)
	if m.startedOpponent != "opponent2" {
		t.Fatal(m.startedOpponent)
	}
}

func TestHirePKFailureMidwaySkipsRemainingAttempts(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		s.runHirePK(ctx, 1, 10001, "own", cfg)
	}
	m.startErrors = map[string]error{"opponent": fmt.Errorf("%w: restricted", mokant.ErrHirePKRejected)}
	s.runHirePK(ctx, 1, 10001, "own", cfg)
	s.runHirePK(ctx, 1, 10001, "own", cfg)
	if !reflect.DeepEqual(m.started, []string{"opponent", "opponent", "opponent2"}) {
		t.Fatal(m.started)
	}
}

func TestHirePKDoesNotTryFourthWhenOnlyOneOpponent(t *testing.T) {
	s, m, cfg := hirePKTestScheduler(t, 0)
	m.opponents = []mokant.HirePKPet{{QQ: "30003", PetID: "opponent"}}
	for i := 0; i < 20; i++ {
		s.runHirePK(context.Background(), 1, 10001, "own", cfg)
	}
	if len(m.started) != 3 || len(m.previewed) != 3 {
		t.Fatalf("starts=%v previews=%v", m.started, m.previewed)
	}
}
