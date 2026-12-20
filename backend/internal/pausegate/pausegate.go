 
 
 
 
 
 
 
package pausegate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/timeutil"
)

const (
	DefaultNightPauseStart   = "01:30"
	DefaultNightPauseEnd     = "06:30"
	DefaultTaskGapSeconds    = int64(0)
	DefaultSettleWaitSeconds = int64(0)
	DefaultAdventureInterval = int64(15)
	MinAdventureInterval     = int64(5)
	MaxAdventureInterval     = int64(30)
	MaxTaskGapSeconds        = int64(3600)
	MaxSettleWaitSeconds     = int64(300)
)

 
func ParseClock(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, false
	}
	hour, err1 := strconv.Atoi(parts[0])
	minute, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, false
	}
	return hour*60 + minute, true
}

 
func FormatClock(minutes int) string {
	if minutes < 0 {
		minutes = 0
	}
	minutes %= 24 * 60
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

 
func NormalizeClock(value, fallback string) string {
	if minutes, ok := ParseClock(value); ok {
		return FormatClock(minutes)
	}
	if minutes, ok := ParseClock(fallback); ok {
		return FormatClock(minutes)
	}
	return fallback
}

 
func NormalizeTaskGapSeconds(seconds int64) int64 {
	if seconds < 0 {
		return 0
	}
	if seconds > MaxTaskGapSeconds {
		return MaxTaskGapSeconds
	}
	return seconds
}

 
 
func NormalizeAdventureIntervalSeconds(seconds int64) int64 {
	if seconds <= 0 {
		return DefaultAdventureInterval
	}
	if seconds < MinAdventureInterval {
		return MinAdventureInterval
	}
	if seconds > MaxAdventureInterval {
		return MaxAdventureInterval
	}
	return seconds
}

 
func NormalizeSettleWaitSeconds(seconds int64) int64 {
	if seconds < 0 {
		return 0
	}
	if seconds > MaxSettleWaitSeconds {
		return MaxSettleWaitSeconds
	}
	return seconds
}

 
func InWindow(now time.Time, startMin, endMin int) bool {
	local := now.In(timeutil.Beijing)
	current := local.Hour()*60 + local.Minute()
	switch {
	case startMin < endMin:
		return current >= startMin && current < endMin
	case startMin > endMin:
		return current >= startMin || current < endMin
	default:
		return false
	}
}

 
func Remaining(enabled bool, start, end string, now time.Time) (time.Duration, bool) {
	if !enabled {
		return 0, false
	}
	startMin, okStart := ParseClock(start)
	if !okStart {
		startMin, _ = ParseClock(DefaultNightPauseStart)
	}
	endMin, okEnd := ParseClock(end)
	if !okEnd {
		endMin, _ = ParseClock(DefaultNightPauseEnd)
	}
	if startMin == endMin {
		return 0, false
	}
	local := now.In(timeutil.Beijing)
	if !InWindow(local, startMin, endMin) {
		return 0, false
	}
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, timeutil.Beijing)
	endAt := dayStart.Add(time.Duration(endMin) * time.Minute)
	if !endAt.After(local) {
		endAt = endAt.Add(24 * time.Hour)
	}
	wait := endAt.Sub(local)
	if wait < time.Second {
		wait = time.Second
	}
	return wait, true
}

 
 
func BindingRemaining(ctx context.Context, db database.Store, bindingID int64) (time.Duration, bool) {
	var enabled int
	var start, end string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(night_pause_enabled, 0), COALESCE(night_pause_start, ''), COALESCE(night_pause_end, '')
		FROM pet_auto_control_configs WHERE qq_binding_id = ?`, bindingID).Scan(&enabled, &start, &end); err != nil {
		return 0, false
	}
	return Remaining(enabled == 1, start, end, timeutil.Current())
}
