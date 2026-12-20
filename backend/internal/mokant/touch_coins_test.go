package mokant

import (
	"encoding/hex"
	"fmt"
	"testing"
)

func touchCoinsPacket(amount uint64) string {
	gold := packetNumber(nil, 1, amount)
	entry := appendPacketBytes(packetNumber(nil, 1, 5), 2, string(gold))
	return hex.EncodeToString(appendPacketBytes(nil, 4, string(appendPacketBytes(nil, 1, string(entry)))))
}

func TestTouchCoinsNativeFlow(t *testing.T) {
	for _, scenario := range []string{"increase", "unchanged", "decrease", "before_error", "after_error", "touch_error", "delayed_increase"} {
		t.Run(scenario, func(t *testing.T) {
			reads, writes := 0, 0
			c := connectedTestClient(t, func(req map[string]any) string {
				p := req["params"].(map[string]any)
				raw, _ := hex.DecodeString(p["data"].(string))
				outer, _ := readWireMessage(raw)
				body, _ := dailyShareMessage(outer, 4)
				switch p["cmd"] {
				case "OidbSvcTrpcTcp.0x9acb_0":
					reads++
					if wireText(body, 1) != "own-pet" || wireText(body, 2) != string([]byte{5}) {
						t.Error("wrong balance request")
					}
					if scenario == "before_error" || (scenario == "after_error" && writes > 0) {
						return packetReply(req, "2200")
					}
					amount := uint64(100)
					if writes > 0 && (scenario == "increase" || scenario == "delayed_increase" && reads > 2) {
						amount = 105
					}
					if writes > 0 && scenario == "decrease" {
						amount = 95
					}
					return packetReply(req, touchCoinsPacket(amount))
				case "OidbSvcTrpcTcp.0x99c2_0":
					writes++
					if wireNumber(body, 1) != 20002 {
						t.Error("wrong touch target")
					}
					if scenario == "touch_error" {
						return packetReply(req, "1801")
					}
					return packetReply(req, "2200")
				default:
					t.Errorf("unexpected command %v", p["cmd"])
					return packetReply(req, "")
				}
			})
			result, err := c.TouchFriendPetCoins(t.Context(), 10001, "20002", "friend-pet", "own-pet")
			if writes > 1 {
				t.Fatal("touch replayed")
			}
			if scenario == "before_error" {
				if err == nil || writes != 0 {
					t.Fatal("sent without baseline")
				}
				return
			}
			if scenario == "touch_error" {
				if err == nil || writes != 1 {
					t.Fatal("touch rejection lost")
				}
				return
			}
			if err != nil || writes != 1 {
				t.Fatalf("result=%+v error=%v writes=%d", result, err, writes)
			}
			if scenario == "after_error" {
				if result.BalanceChecked || result.BalanceError == "" {
					t.Fatal("missing balance reported as checked")
				}
				return
			}
			want := int64(0)
			if scenario == "increase" || scenario == "delayed_increase" {
				want = 5
			}
			if scenario == "decrease" {
				want = -5
			}
			if !result.BalanceChecked || result.CoinsBefore != 100 || result.CoinsDelta != want {
				t.Fatal(fmt.Sprintf("wrong measurement %+v", result))
			}
		})
	}
}

func TestNativeCoinsRecognizesZeroAndRejectsMissingEntry(t *testing.T) {
	reply := touchCoinsPacket(0)
	c := connectedTestClient(t, func(req map[string]any) string { return packetReply(req, reply) })
	if coins, e := c.GetNativePetCoins(t.Context(), 1, "own"); e != nil || coins != 0 {
		t.Fatalf("zero lost: %d %v", coins, e)
	}
	reply = "2200"
	if _, e := c.GetNativePetCoins(t.Context(), 1, "own"); e == nil {
		t.Fatal("missing entry treated as zero")
	}
}
