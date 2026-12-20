package autocontrol

import (
	"context"
	"testing"

	"qq-pet/backend/internal/mokant"
)

func hireTestStatus(code int64) map[string]any {
	return map[string]any{"response": map[string]any{"field_1": map[string]any{"field_1": code}}}
}

func TestWorkHireDecisionDoesNotTreatAnUnknownStartAsAGameRejection(t *testing.T) {
	d := &workHireDecision{}
	d.observeStart(context.DeadlineExceeded)
	if d.start != "result_unknown" || isHireRejected(context.DeadlineExceeded) {
		t.Fatal("unknown response must not allow switching targets")
	}
	d.observeStart(&mokant.ActionError{Code: 135080, Message: "restricted"})
	if d.start != "restricted" {
		t.Fatalf("expected existing restriction protection: %+v", d)
	}
	d.observeStart(mokant.ErrActionNotSent)
	if d.start != "not_sent" {
		t.Fatalf("expected distinct not-sent outcome: %+v", d)
	}
}
