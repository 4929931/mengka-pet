package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/taskgroups"
	"qq-pet/backend/internal/timeutil"
)

// UseTaskGroups must be called before Start. Standalone tests can still use
// legacy timers; the new server entry point supplies this shared engine.
func (s *Scheduler) UseTaskGroups(engine *taskgroups.Engine) { s.groups = engine }

func (s *Scheduler) startGroupedBinding(parent context.Context, id int64, qq string) {
	s.mu.Lock()
	if s.cancel == nil || s.workers[id] != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	worker := &bindingWorker{cancel: cancel, coinBagTrigger: make(chan struct{}, 1),
		coinBagClaimSignal: make(chan struct{}, 1), nextInterval: bindingTickInterval,
		hireIdleCache: make(map[string]hireIdleCacheEntry)}
	s.workers[id] = worker
	s.workerWG.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.workerWG.Done()
		<-ctx.Done()
		s.mu.Lock()
		if s.workers[id] == worker {
			delete(s.workers, id)
		}
		s.mu.Unlock()
	}()
	add := func(kind string, group taskgroups.Group, interval, timeout time.Duration, run func(context.Context) taskgroups.Result) bool {
		initial := time.Duration((uint64(id)*2654435761)%15) * time.Second
		if group == taskgroups.Core {
			initial = 0
		}
		err := s.groups.Register(ctx, taskgroups.Job{Key: taskgroups.Key{BindingID: id, Kind: "auto/" + kind},
			Group: group, Initial: initial, Interval: interval, Timeout: timeout,
			AccountSerial: false, Run: func(jobCtx context.Context) taskgroups.Result {
				result := run(jobCtx)
				actions := map[string]string{"touch": "touch_check", "coin_scan": "coin_bag_friend", "coin_self": "coin_bag_self", "welfare": "welfare_check"}
				names := map[string]string{"touch": "摸一摸前置检查", "coin_scan": "好友福袋检查", "coin_self": "自己福袋检查", "welfare": "每日福利检查"}
				if action := actions[kind]; action != "" {
					s.recordTaskFailure(id, action, "", names[kind], result.Err)
				}
				return result
			}})
		if err != nil {
			s.log.Error("分组任务注册失败", "binding_id", id, "kind", kind, "error", err)
			cancel()
			return false
		}
		return true
	}
	wrap := func(run func(context.Context, int64, string)) func(context.Context) taskgroups.Result {
		return func(ctx context.Context) taskgroups.Result { run(ctx, id, qq); return taskgroups.Result{} }
	}
	if !add("activity", taskgroups.Core, bindingTickInterval, 30*time.Second, func(ctx context.Context) taskgroups.Result {
		s.runBinding(ctx, id, qq)
		s.mu.Lock()
		next := worker.nextInterval
		s.mu.Unlock()
		return taskgroups.Result{After: next}
	}) || !add("care", taskgroups.Core, 5*time.Second, 30*time.Second, wrap(s.runPetCareTick)) {
		return
	}
	if !add("poke", taskgroups.Interaction, pokeIdleRetry, 20*time.Second, func(ctx context.Context) taskgroups.Result {
		s.runAutoPokeTick(ctx, id, qq)
		return taskgroups.Result{After: s.workerPokeWait(id)}
	}) {
		return
	}
	for _, job := range []struct {
		kind string
		run  func(context.Context, int64, string)
	}{
		{"feed_friend", s.runAutoFeedFriendTick}, {"bathe_friend", s.runAutoBatheFriendTick},
		{"friend_sync", s.runFriendPetSyncTick},
	} {
		if !add(job.kind, taskgroups.Interaction, 30*time.Second, 45*time.Second, wrap(job.run)) {
			return
		}
	}
	if !add("coin_self", taskgroups.Interaction, 10*time.Second, 30*time.Second, func(ctx context.Context) taskgroups.Result {
		s.runCoinBagSelfTick(ctx, worker, id, qq)
		return taskgroups.Result{}
	}) || !add("coin_scan", taskgroups.Interaction, 10*time.Second, 30*time.Second, func(ctx context.Context) taskgroups.Result {
		return s.runGroupedCoinScan(ctx, worker, id, qq)
	}) || !add("coin_claim", taskgroups.Interaction, coinBagClaimInterval, 30*time.Second, func(ctx context.Context) taskgroups.Result {
		if s.quietNow(ctx, id) {
			return taskgroups.Result{}
		}
		worker.coinBagClaimMu.Lock()
		var item *coinBagClaimItem
		if len(worker.coinBagClaimQueue) > 0 {
			copy := worker.coinBagClaimQueue[0]
			worker.coinBagClaimQueue = worker.coinBagClaimQueue[1:]
			item = &copy
		}
		worker.coinBagClaimMu.Unlock()
		if item != nil {
			s.claimOneFriendCoinBag(ctx, id, *item)
		}
		return taskgroups.Result{}
	}) || !add("touch", taskgroups.Interaction, time.Minute, 30*time.Second, func(ctx context.Context) taskgroups.Result {
		return s.runGroupedTouch(ctx, worker, id, qq)
	}) || !add("welfare", taskgroups.Daily, 24*time.Hour, welfareRunTimeout+10*time.Second, func(ctx context.Context) taskgroups.Result {
		return taskgroups.Result{After: s.processWelfare(ctx, id, qq, true)}
	}) {
		return
	}
}

type groupTouchRound struct {
	day       string
	revision  int64
	friends   []string
	cursor    int
	failed    bool
	attempted map[string]bool
}

func (s *Scheduler) runGroupedTouch(ctx context.Context, worker *bindingWorker, id int64, qq string) taskgroups.Result {
	cfg, err := LoadConfig(ctx, s.db, id)
	if err != nil || !cfg.AutoTouchFriendEnabled || touchFriendDoneToday(cfg) || s.quietNow(ctx, id) {
		return taskgroups.Result{Err: err}
	}
	if _, err = s.checkBindingReady(ctx, id, qq); err != nil {
		return taskgroups.Result{Err: err}
	}
	library, err := friendlibrary.Load(ctx, s.db, id)
	if err != nil || !library.Initialized {
		return taskgroups.Result{Err: err}
	}
	day := timeutil.Current().Format("2006-01-02")
	if worker.groupTouch == nil || worker.groupTouch.day != day || worker.groupTouch.revision != library.Revision {
		attempted, failed, readErr := s.loadGroupedTouchAttempts(ctx, id)
		if readErr != nil {
			return taskgroups.Result{Err: readErr}
		}
		if previous := worker.groupTouch; previous != nil && previous.day == day {
			for friend := range previous.attempted {
				attempted[friend] = true
			}
			failed = failed || previous.failed
		}
		round := &groupTouchRound{day: day, revision: library.Revision, attempted: attempted, failed: failed}
		for _, friend := range library.Friends {
			if friend.HasSpark && !attempted[friend.FriendQQ] {
				round.friends = append(round.friends, friend.FriendQQ)
			}
		}
		worker.groupTouch = round
		if len(round.friends) > 0 {
			return taskgroups.Result{After: touchFriendRandomGap()}
		}
	}
	round := worker.groupTouch
	if round.cursor < len(round.friends) {
		friend := round.friends[round.cursor]
		round.cursor++
		if round.attempted == nil {
			round.attempted = make(map[string]bool)
		}
		round.attempted[friend] = true
		_, _, err = s.touchLibraryFriendResult(ctx, id, mustInt64(qq), friend)
		if errors.Is(err, mokant.ErrActionNotSent) {
			delete(round.attempted, friend)
			round.cursor--
			return taskgroups.Result{}
		}
		if err != nil {
			round.failed = true
		}
		// Waiting is a new due time: no interaction-account slot is held.
		return taskgroups.Result{After: touchFriendRandomGap(), Err: err}
	}
	if !round.failed {
		s.markTouchFriendDone(ctx, id)
	}
	// Failed/ambiguous submissions are not blindly retried at the end of a
	// round. Completed-friend history still survives scheduler restarts.
	return taskgroups.Result{After: 10 * time.Minute}
}

// Successful and failed actual submissions both represent an attempt.
// Unknown-result requests must not be replayed merely because the roster
// revision or scheduler worker changed. A failed history read fails closed.
func (s *Scheduler) loadGroupedTouchAttempts(ctx context.Context, id int64) (map[string]bool, bool, error) {
	now := timeutil.Current()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, timeutil.Beijing).Format(time.RFC3339)
	rows, err := s.db.QueryContext(ctx, `SELECT activity,details,success FROM pet_auto_control_logs
		WHERE qq_binding_id=? AND action='touch_friend' AND created_at>=?`, id, start)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	attempted := make(map[string]bool)
	failed := false
	for rows.Next() {
		var friend, details string
		var success bool
		if err = rows.Scan(&friend, &details, &success); err != nil {
			return nil, false, err
		}
		if mustInt64(friend) <= 0 {
			var item struct {
				Friend string `json:"friend_uin"`
			}
			if json.Unmarshal([]byte(details), &item) != nil {
				continue
			}
			friend = item.Friend
		}
		if mustInt64(friend) <= 0 {
			continue
		}
		attempted[friend] = true
		failed = failed || !success
	}
	return attempted, failed, rows.Err()
}

type groupCoinRound struct {
	revision int64
	friends  []friendlibrary.Entry
	cursor   int
	myPetID  string
}

func (s *Scheduler) runGroupedCoinScan(ctx context.Context, worker *bindingWorker, id int64, qq string) taskgroups.Result {
	cfg, err := LoadConfig(ctx, s.db, id)
	if err != nil || !cfg.AutoCoinBagFriendEnabled || s.isCoinBagFriendLimitReached(id) || s.quietNow(ctx, id) {
		return taskgroups.Result{Err: err}
	}
	library, err := friendlibrary.Load(ctx, s.db, id)
	if err != nil || !library.Initialized {
		return taskgroups.Result{Err: err}
	}
	if _, err = s.checkBindingReady(ctx, id, qq); err != nil {
		return taskgroups.Result{Err: err}
	}
	if worker.groupCoin == nil {
		interval := time.Duration(normalizeCoinBagIntervalSeconds(cfg.AutoCoinBagFriendInterval)) * time.Second
		if last, err := time.Parse(time.RFC3339, cfg.AutoCoinBagFriendLastRunAt); err == nil &&
			timeutil.Current().Before(last.Add(interval)) {
			return taskgroups.Result{}
		}
	}
	if worker.groupCoin == nil || worker.groupCoin.revision != library.Revision {
		myPet := s.petID(ctx, mustInt64(qq))
		if myPet == "" {
			return taskgroups.Result{}
		}
		worker.groupCoin = &groupCoinRound{revision: library.Revision, friends: library.Friends, myPetID: myPet}
	}
	round := worker.groupCoin
	whitelist := normalizeWhitelist(cfg.AutoCoinBagFriendWhitelist)
	eligible := func(friend friendlibrary.Entry) bool {
		if friend.FriendQQ == qq || !friend.HasPet || !friend.PetKnown || friend.PetID == "" {
			return false
		}
		if len(whitelist) == 0 {
			return true
		}
		for _, allowed := range whitelist {
			if strings.TrimSpace(allowed) == friend.FriendQQ {
				return true
			}
		}
		return false
	}
	for round.cursor < len(round.friends) {
		friend := round.friends[round.cursor]
		round.cursor++
		if !eligible(friend) {
			continue
		}
		current, allowed, err := friendlibrary.Allowed(ctx, s.db, id, friend.FriendQQ, friendlibrary.CoinBag)
		if err != nil {
			return taskgroups.Result{Err: err}
		}
		if !allowed || current.PetID != friend.PetID {
			continue
		}
		bag, found := s.checkedCoinBag(ctx, id, mustInt64(qq), friend.PetID, "coin_bag_friend", friend.FriendQQ)
		if found && canClaimCoinBag(bag) {
			s.enqueueCoinBagClaim(id, coinBagClaimItem{qq: qq, myPetID: round.myPetID,
				friendQQ: friend.FriendQQ, friendPetID: friend.PetID, coinbagID: bag.CoinbagID})
		}
		_, err = s.db.ExecContext(ctx, `UPDATE qq_friends SET coin_bag_checked_at=? WHERE qq_binding_id=? AND friend_qq=?`,
			timeutil.Now(), id, friend.FriendQQ)
		// One friend per slot; another ready account/task can run before the
		// next item. Membership always comes from the library, not this cache.
		return taskgroups.Result{After: 50 * time.Millisecond, Err: err}
	}
	now := timeutil.Now()
	if _, err = s.db.ExecContext(ctx, `UPDATE pet_auto_control_configs SET auto_coin_bag_friend_last_run_at=?,updated_at=?
		WHERE qq_binding_id=?`, now, now, id); err != nil {
		return taskgroups.Result{Err: err}
	}
	worker.groupCoin = nil
	return taskgroups.Result{}
}
