package autopk

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

 
 
 
 
 
 
 
type HireRecallState struct {
	storyID string
	 
	storyStartedAt int64
	storyDuration  int64
	storyElapsed   int64
	 
	detectedStory string
	 
	recalled map[string]bool
	 
	confirmed map[string]bool
	 
	mine map[string]bool
	 
	 
	pending map[string]string
	 
	known     map[string]string
	notices   []mokant.HiredNotice
	lastFetch time.Time
}

func newHireRecallState() *HireRecallState {
	return &HireRecallState{
		confirmed: map[string]bool{},
		mine:      map[string]bool{},
		known:     map[string]string{},
		recalled:  map[string]bool{},
		pending:   map[string]string{},
	}
}

 
func noticeKey(n mokant.HiredNotice) string {
	return fmt.Sprintf("%d:%d:%s", n.AtMillis, n.Scene, n.Employer)
}

 
func windowRange(startedAt, duration, elapsed, nowMs int64) (int64, int64) {
	const slackMs int64 = 3 * 60_000
	base := startedAt * 1000
	if base <= 0 {
		el := elapsed
		if el <= 0 {
			el = 30
		}
		base = nowMs - el*1000
	}
	dur := duration * 1000
	if dur <= 0 {
		dur = 4 * 3600 * 1000
	}
	return base - slackMs, base + dur
}

 
 
func hireNoticeMatch(notices []mokant.HiredNotice, storyID string, startedAt, duration, elapsed, nowMs int64, known map[string]string) *mokant.HiredNotice {
	start, end := windowRange(startedAt, duration, elapsed, nowMs)
	for i := range notices {
		n := notices[i]
		if n.AtMillis < start || n.AtMillis > end {
			continue
		}
		if bound, ok := known[noticeKey(n)]; ok && bound != storyID {
			continue
		}
		return &n
	}
	return nil
}

 
func bindUnclaimedNotices(notices []mokant.HiredNotice, prev hireActivityInfo, known map[string]string) {
	if prev.StoryID == "" {
		return
	}
	start, end := windowRange(prev.StartedAt, prev.Duration, prev.Elapsed, timeutil.Current().UnixMilli())
	for _, n := range notices {
		if n.AtMillis < start || n.AtMillis > end {
			continue
		}
		if _, ok := known[noticeKey(n)]; !ok {
			known[noticeKey(n)] = prev.StoryID
		}
	}
}

 
 
func (s *Scheduler) storyStartedByUs(ctx context.Context, bindingID int64, storyID string) bool {
	if strings.TrimSpace(storyID) == "" {
		return false
	}
	var current string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(current_story_id,'') FROM pet_auto_control_states WHERE qq_binding_id = ?`, bindingID).Scan(&current); err == nil && strings.TrimSpace(current) == storyID {
		return true
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pet_auto_control_completions WHERE qq_binding_id = ? AND story_id = ?`, bindingID, storyID).Scan(&count); err == nil && count > 0 {
		return true
	}
	return false
}

 
type hireActivityInfo struct {
	Activity string
	StoryID  string
	StartedAt int64  
	Duration  int64  
	Elapsed   int64  
	Remaining int64  
}

func parseHireActivity(raw json.RawMessage) (hireActivityInfo, bool) {
	root := decode(raw)
	activity := strings.ToLower(strings.TrimSpace(findString(raw, "activity")))
	info := hireActivityInfo{
		Activity: activity,
		StoryID:  findString(raw, "story_id"),
	}
	if v, ok := findNumber(root, "start_time", "started_at"); ok {
		info.StartedAt = v
	}
	if v, ok := findNumber(root, "total_seconds", "duration_seconds"); ok {
		info.Duration = v
	}
	if v, ok := findNumber(root, "left_seconds", "remaining_seconds"); ok {
		info.Remaining = v
	}
	if v, ok := findNumber(root, "elapsed_seconds"); ok {
		info.Elapsed = v
	}
	if info.Elapsed == 0 && info.Duration > 0 && info.Remaining >= 0 {
		info.Elapsed = info.Duration - info.Remaining
		if info.Elapsed < 0 {
			info.Elapsed = 0
		}
	}
	if info.Activity != "" && info.Activity != "work" && info.Activity != "打工" {
		return info, false
	}
	if strings.TrimSpace(info.StoryID) == "" {
		return info, false
	}
	return info, true
}

 
func (s *Scheduler) refreshHiredNotices(ctx context.Context, selfID int64, state *HireRecallState) bool {
	raw, err := s.client.FetchHiredNotices(ctx, selfID)
	if err != nil {
		state.lastFetch = time.Now()
		return false
	}
	state.notices = raw
	state.lastFetch = time.Now()
	return true
}

 
 
 
 
 
 
 
func (s *Scheduler) handleHireActivity(ctx context.Context, bindingID, selfID int64, state *HireRecallState, raw json.RawMessage, selfQQ string) (hireActivityInfo, bool, *mokant.HiredNotice, bool) {
	if state == nil {
		return hireActivityInfo{}, false, nil, false
	}
	info, working := parseHireActivity(raw)
	 
	if state.storyID != "" && state.storyID != info.StoryID {
		bindUnclaimedNotices(state.notices, hireActivityInfo{
			StoryID:   state.storyID,
			StartedAt: state.storyStartedAt,
			Duration:  state.storyDuration,
			Elapsed:   state.storyElapsed,
		}, state.known)
		 
		for key := range state.pending {
			if _, ok := state.known[key]; !ok {
				state.known[key] = state.storyID
			}
		}
		state.pending = map[string]string{}
		state.storyID = ""
	}
	if !working {
		return info, false, nil, false
	}
	if state.storyID != info.StoryID {
		state.storyID = info.StoryID
		state.storyStartedAt = info.StartedAt
		state.storyDuration = info.Duration
		state.storyElapsed = info.Elapsed
	}
	 
	if state.confirmed[info.StoryID] {
		return info, true, nil, true
	}
	 
	 
	own := state.mine[info.StoryID]
	if !own && s.storyStartedByUs(ctx, bindingID, info.StoryID) {
		state.mine[info.StoryID] = true
		own = true
	}
	 
	 
	{
		start, end := windowRange(info.StartedAt, info.Duration, info.Elapsed, timeutil.Current().UnixMilli())
		for _, n := range state.notices {
			key := noticeKey(n)
			if n.AtMillis < start || n.AtMillis > end {
				continue
			}
			if _, ok := state.known[key]; !ok {
				state.pending[key] = info.StoryID
			}
		}
	}
	if own {
		state.storyElapsed = info.Elapsed
		return info, false, nil, true
	}
	nowMs := timeutil.Current().UnixMilli()
	notice := hireNoticeMatch(state.notices, info.StoryID, info.StartedAt, info.Duration, info.Elapsed, nowMs, state.known)
	if notice == nil {
		 
		 
		fresh := 5 * time.Minute
		if info.Elapsed >= 0 && info.Elapsed <= 30*60 {
			fresh = time.Minute
		}
		if state.lastFetch.IsZero() || time.Since(state.lastFetch) >= fresh {
			s.refreshHiredNotices(ctx, selfID, state)
		}
		notice = hireNoticeMatch(state.notices, info.StoryID, info.StartedAt, info.Duration, info.Elapsed, nowMs, state.known)
	}
	state.storyElapsed = info.Elapsed
	if notice == nil {
		 
		return info, false, nil, false
	}
	state.confirmed[info.StoryID] = true
	state.known[noticeKey(*notice)] = info.StoryID
	return info, true, notice, false
}

 
func hireProgress(info hireActivityInfo) (int64, bool) {
	if info.Duration <= 0 {
		return 0, false
	}
	left := info.Remaining
	if left <= 0 && info.StartedAt > 0 {
		left = info.Duration - (timeutil.Current().Unix() - info.StartedAt)
	}
	if left < 0 {
		left = 0
	}
	return (info.Duration - left) * 100 / info.Duration, true
}
