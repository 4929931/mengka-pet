package autocontrol

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

func TestTaskFailureVisibleAndDeduplicated(t *testing.T) {
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec("INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001')"); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{db: db}
	err := &mokant.ActionError{Code: 0, Message: "当前 QQ 等级为 42 级，此 API 至少需要 64 级"}
	for i := 0; i < 2; i++ {
		s.recordTaskFailure(1, "touch_check", "20001", "摸一摸前置检查", err)
	}
	s.recordTaskFailure(1, "touch_check", "20001", "摸一摸前置检查", context.Canceled)
	s.recordTaskFailure(1, "touch_check", "20001", "摸一摸前置检查", mokant.ErrActionNotSent)
	var count int
	var message, details string
	if err := db.QueryRow("SELECT COUNT(*),message,details FROM pet_auto_control_logs").Scan(&count, &message, &details); err != nil {
		t.Fatal(err)
	}
	if count != 1 || !strings.Contains(message, "64") || details != err.Error() {
		t.Fatalf("unexpected logs: count=%d message=%q details=%q", count, message, details)
	}
	// A distinct failure and a different target must remain visible immediately.
	s.recordTaskFailure(1, "touch_check", "20001", "摸一摸前置检查", errors.New("connection refused"))
	s.recordTaskFailure(1, "touch_check", "20002", "摸一摸前置检查", err)
	if _, e := db.Exec("UPDATE pet_auto_control_logs SET created_at=?", timeutil.Current().Add(-6*time.Minute).Format(time.RFC3339)); e != nil {
		t.Fatal(e)
	}
	s.recordTaskFailure(1, "touch_check", "20001", "摸一摸前置检查", err)
	if e := db.QueryRow("SELECT COUNT(*) FROM pet_auto_control_logs").Scan(&count); e != nil || count != 4 {
		t.Fatalf("dedup scope/expiry: count=%d err=%v", count, e)
	}
}

func TestWelfareExplicitWriteDenial(t *testing.T) {
	err := &mokant.ActionError{Code: 100, Message: "金币不足"}
	got := welfareWriteFailure("奖励", err)
	if got.status != "failed" || !strings.Contains(got.message, "金币不足") {
		t.Fatalf("denial must retain reason: %+v", got)
	}
	if got := welfareReadFailure("奖励", context.DeadlineExceeded); !strings.Contains(got.message, "超时") {
		t.Fatalf("read timeout should explain connection issue: %+v", got)
	}
	if got := welfareWriteFailure("奖励", context.DeadlineExceeded); got.status != "unknown" {
		t.Fatalf("write timeout must remain unconfirmed: %+v", got)
	}
}
