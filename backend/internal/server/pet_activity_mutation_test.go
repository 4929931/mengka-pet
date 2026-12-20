package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"qq-pet/backend/internal/mokant"
	"strings"
	"testing"
)

func TestMaySettleOnlyCurrentFinishedActivity(t *testing.T) {
	for _, test := range []struct {
		name, state, story string
		allowed            bool
	}{
		{"finished", `"story_id":"6400_current","remaining_seconds":0,"finished":true`, "6400_current", true},
		{"running at zero", `"story_id":"6400_current","remaining_seconds":0,"finished":false`, "6400_current", false},
		{"settled adventure retained by node", `"story_id":"6700_previous","state_code":0,"remaining_seconds":0,"finished":true`, "6700_previous", false},
		{"adventure still awaiting payout", `"story_id":"6700_current","state_code":101,"remaining_seconds":0,"finished":true`, "6700_current", true},
		{"stale", `"story_id":"6400_current","remaining_seconds":0,"finished":true`, "6400_old", false},
		{"PK uses separate flow", `"story_id":"6900_current","finished":true`, "6900_current", false},
		{"finish flag missing", `"story_id":"6400_current","state_code":51,"remaining_seconds":0`, "6400_current", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(`{"data":{"operation":"activity.status","response":{%s}}}`, test.state))
			if actual := maySettlePetActivity(raw, test.story); actual != test.allowed {
				t.Fatalf("settlement eligibility = %t, want %t", actual, test.allowed)
			}
		})
	}
	for _, raw := range []string{
		`{"data":{"response":{"field_1":{"field_1":"51"},"field_2":"6400_current"}}}`,
		`{"data":{"response":{"field_1":{"field_1":"51","field_2":"1"},"field_2":"6400_current"}}}`,
	} {
		if maySettlePetActivity([]byte(raw), "6400_current") {
			t.Fatal("incomplete legacy activity should not settle")
		}
	}
	finished := `{"data":{"response":{"field_1":{"field_1":"51","field_2":"0"},"field_2":"6400_current"}}}`
	if !maySettlePetActivity([]byte(finished), "6400_current") {
		t.Fatal("finished legacy activity should settle")
	}
}

func TestNormalizeActivityStatusHidesSettledAdventure(t *testing.T) {
	raw := []byte(`{"data":{"operation":"activity.status","response":{"story_id":"6700_previous","state_code":0,"remaining_seconds":0,"finished":true}}}`)
	status, ok := normalizeActivityStatus(raw).(map[string]any)
	if !ok || status["story_id"] != "" || status["finished"] != false {
		t.Fatalf("settled adventure should appear idle: %#v", status)
	}
}

func TestPetMutationAccountRestrictionIsDefinitive(t *testing.T) {
	recorder := httptest.NewRecorder()
	writePetMutationError(recorder, "喂食", "库存", fmt.Errorf("framework: %w", mokant.ErrPetAccountRestricted))
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "账号当前部分功能使用受限") {
		t.Fatalf("unexpected mutation response: %d %s", recorder.Code, recorder.Body.String())
	}
}
