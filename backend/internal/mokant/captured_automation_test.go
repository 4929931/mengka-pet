package mokant

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"testing"
)

func capturedFixtures(t *testing.T) map[string]string {
	t.Helper()
	raw, e := os.ReadFile("testdata/captured-automation.json")
	if e != nil {
		t.Fatal(e)
	}
	var fixtures map[string]string
	if e = json.Unmarshal(raw, &fixtures); e != nil {
		t.Fatal(e)
	}
	return fixtures
}
func packetReply(req map[string]any, data string) string {
	b, _ := json.Marshal(map[string]any{"type": "action_result", "id": req["id"], "status": "ok", "retcode": 0, "data": data})
	return string(b)
}

func TestCoffeeCapturedFlowAndConfirmation(t *testing.T) {
	for _, confirm := range []bool{true, false} {
		t.Run(map[bool]string{true: "confirmed", false: "unchanged_process"}[confirm], func(t *testing.T) {
			fixtures := capturedFixtures(t)
			writes := 0
			client := connectedTestClient(t, func(req map[string]any) string {
				params := req["params"].(map[string]any)
				var response string
				request, _ := hex.DecodeString(params["data"].(string))
				outer, _ := readWireMessage(request)
				body, _ := dailyShareMessage(outer, 4)
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x975c_1":
					body := appendPacketBytes(nil, 3, "6400_dynamic-story")
					body = packetNumber(body, 4, 7)
					response = hex.EncodeToString(appendPacketBytes(nil, 4, string(body)))
				case "OidbSvcTrpcTcp.0x975f_1":
					if wireText(body, 1) != "6400_dynamic-story" || wireText(body, 2) != "dynamic-pet" {
						t.Error("captured identity replayed")
					}
					response = fixtures["process_before"]
					if writes > 0 && confirm {
						response = fixtures["process_after"]
					}
				case "OidbSvcTrpcTcp.0x9d9e_0":
					writes++
					if wireText(body, 1) != "dynamic-pet" || wireText(body, 2) != "6400_dynamic-story" || wireText(body, 5) == "" {
						t.Error("missing current identity or nonce")
					}
					item, e := dailyShareMessage(body, 4)
					if e != nil || wireNumber(item, 1) != 357 || wireNumber(item, 2) != 1 || wireNumber(item, 3) != 1 {
						t.Error("invalid item request")
					}
					response = fixtures["use"]
				default:
					t.Errorf("unexpected command %v", params["cmd"])
				}
				return packetReply(req, response)
			})
			state, e := client.GetWorkCoffee(t.Context(), 10001, "dynamic-pet")
			if e != nil || !state.Available || state.Stock != 96 {
				t.Fatalf("state %+v: %v", state, e)
			}
			e = client.UseWorkCoffee(t.Context(), 10001, "dynamic-pet", state)
			if (e == nil) != confirm || writes != 1 {
				t.Fatalf("writes=%d error=%v", writes, e)
			}
		})
	}
}

func TestCareReadsCurrentValuesAndMissingZero(t *testing.T) {
	for _, zero := range []bool{false, true} {
		t.Run(map[bool]string{true: "zero", false: "current"}[zero], func(t *testing.T) {
			metric := func(kind uint64, value float32) []byte {
				b := []byte{0x15}
				b = binary.LittleEndian.AppendUint32(b, math.Float32bits(100))
				if value != 0 {
					b = append(b, 0x1d)
					b = binary.LittleEndian.AppendUint32(b, math.Float32bits(value))
				}
				return packetNumber(b, 6, kind)
			}
			hunger := float32(25)
			if zero {
				hunger = 0
			}
			vitals := appendPacketBytes(nil, 1, string(metric(2, 90)))
			vitals = appendPacketBytes(vitals, 2, string(metric(3, hunger)))
			vitals = appendPacketBytes(vitals, 3, string(metric(5, 18)))
			packet := appendPacketBytes(nil, 4, string(appendPacketBytes(nil, 1, string(vitals))))
			client := connectedTestClient(t, func(req map[string]any) string { return packetReply(req, hex.EncodeToString(packet)) })
			state, e := client.GetNativeCareState(t.Context(), 10001, "pet")
			if e != nil || state.Hunger != float64(hunger) || state.Cleanliness != 18 {
				t.Fatalf("state %+v: %v", state, e)
			}
		})
	}
}

func TestCoffeeRefusesUnavailableStateBeforeWriting(t *testing.T) {
	client := &Client{}
	if e := client.UseWorkCoffee(t.Context(), 10001, "pet", WorkCoffeeState{StoryID: "6400_story", ItemID: 357, Stock: 10, Used: true}); e == nil {
		t.Fatal("used coffee accepted")
	}
}

func TestCoinBagMissingValueMeansNoBag(t *testing.T) {
	entry := packetNumber(nil, 1, 14)
	body := appendPacketBytes(nil, 1, string(entry))
	client := connectedTestClient(t, func(req map[string]any) string {
		return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(body))))
	})
	bag, err := client.GetNativeCoinBag(t.Context(), 10001, "dynamic-pet")
	if err != nil || bag.ID != "" {
		t.Fatalf("empty bag %+v: %v", bag, err)
	}
}

func TestCoinBagReportUsesOwnerAndSelfRecipient(t *testing.T) {
	client := connectedTestClient(t, func(req map[string]any) string {
		params := req["params"].(map[string]any)
		raw, _ := hex.DecodeString(params["data"].(string))
		outer, _ := readWireMessage(raw)
		body, _ := dailyShareMessage(outer, 4)
		if wireText(body, 1) != "friend-pet" {
			t.Error("share report must use owner pet")
		}
		extra, _ := dailyShareMessage(body, 5)
		values := map[string]string{}
		for _, field := range extra[3] {
			row, _ := readWireMessage(field.bytes)
			values[wireText(row, 1)] = wireText(row, 2)
		}
		if values["to_uin"] != "10001" || values["coinbag_id"] != "live-bag" || values["channel"] != "qq_friend" {
			t.Errorf("incorrect share metadata %v", values)
		}
		return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(packetNumber(nil, 3, 4)))))
	})
	coins, e := client.ReportCoinBagShare(t.Context(), 10001, "friend-pet", "live-bag")
	if e != nil || coins != 4 {
		t.Fatalf("coins=%d: %v", coins, e)
	}
}
