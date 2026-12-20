package autocontrol

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
)

func careTestPacket(value float32) string {
	metric := func(kind byte) []byte {
		b := binary.LittleEndian.AppendUint32([]byte{0x15}, math.Float32bits(100))
		b = binary.LittleEndian.AppendUint32(append(b, 0x1d), math.Float32bits(value))
		return append(b, 0x30, kind)
	}
	vitals := append(shareTestText(2, string(metric(3))), shareTestText(3, string(metric(5)))...)
	return hex.EncodeToString(shareTestText(4, string(shareTestText(1, string(vitals)))))
}

func TestCareConfirmsActualChangeAndReconcilesAcrossRestart(t *testing.T) {
	for _, action := range []string{"feed", "bathe"} {
		t.Run(action, func(t *testing.T) {
			var value atomic.Int64
			value.Store(20)
			s := newWelfareFixture(t, func(action string, request map[string]any) (any, error) {
				if action != "send_packet" || request["cmd"] != "OidbSvcTrpcTcp.0x96f2_1" {
					return nil, fmt.Errorf("unexpected action %s", action)
				}
				return careTestPacket(float32(value.Load())), nil
			})
			writes := 0
			s.submitCare(t.Context(), 1, 10001, "pet", action, "item", "unused", true, func() (json.RawMessage, error) {
				writes++
				return json.RawMessage(`{}`), nil
			})
			var successes int
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM pet_auto_control_logs WHERE action=? AND success=1`, action).Scan(&successes)
			if successes != 0 {
				t.Fatal("submission was falsely marked successful")
			}
			s = NewScheduler(s.db, s.client, s.log)
			if !s.reconcilePendingCare(t.Context(), 1, 10001, "pet", action) {
				t.Fatal("restart lost pending operation")
			}
			// Even a direct re-entry cannot consume again while confirmation is pending.
			s.submitCare(t.Context(), 1, 10001, "pet", action, "item", "unused", true, func() (json.RawMessage, error) { writes++; return nil, nil })
			if writes != 1 {
				t.Fatal("unconfirmed care was repeated")
			}
			value.Store(80)
			if !s.reconcilePendingCare(t.Context(), 1, 10001, "pet", action) {
				t.Fatal("missing pending operation")
			}
			if s.reconcilePendingCare(t.Context(), 1, 10001, "pet", action) {
				t.Fatal("confirmed operation remains blocked")
			}
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM pet_auto_control_logs WHERE action=? AND success=1`, action).Scan(&successes)
			if successes != 1 {
				t.Fatalf("confirmed success logs=%d", successes)
			}
		})
	}
}
