package autocontrol

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"qq-pet/backend/internal/mokant"
)

func TestWelfareNodeLevelRestriction(t *testing.T) {
	// Node denials can carry code zero; the typed denial and message matter.
	err := fmt.Errorf("query panel: %w", &mokant.ActionError{Code: 0, Message: "当前 QQ 等级为 42 级，此 API 至少需要 64 级"})
	for _, classify := range []func(string, error) welfareResult{welfareReadFailure, welfareWriteFailure} {
		got := classify("免费高钙奶", err)
		if got.status != "unavailable" || !strings.Contains(got.message, "至少 64 级，当前 42 级") {
			t.Fatalf("explicit node denial lost: %+v", got)
		}
	}
}

func TestWelfareAmbiguousFailureRemainsUnconfirmed(t *testing.T) {
	err := errors.New("connection timed out")
	if got := welfareReadFailure("福利", err); got.status != "failed" {
		t.Fatalf("read timeout: %+v", got)
	}
	if got := welfareWriteFailure("福利", err); got.status != "unknown" {
		t.Fatalf("write timeout must not imply definite failure: %+v", got)
	}
	// Do not expose arbitrary upstream details or classify a transport error as a denial.
	if got := welfareWriteFailure("福利", errors.New("当前 QQ 等级为 42 级，此 API 至少需要 64 级")); got.status != "unknown" {
		t.Fatalf("untyped error: %+v", got)
	}
}
