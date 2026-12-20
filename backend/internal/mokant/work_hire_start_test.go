package mokant

import (
	"encoding/hex"
	"errors"
	"testing"
)

func TestHiredWorkCapturedStart(t *testing.T) {
	for _, outcome := range []string{"ok", "wrong_friend", "missing_story", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			writes := 0
			c := connectedTestClient(t, func(req map[string]any) string {
				writes++
				params := req["params"].(map[string]any)
				if req["action"] != "send_packet" || params["cmd"] != "OidbSvcTrpcTcp.0x975e_1" {
					t.Errorf("unexpected request: %v", req)
				}
				data, _ := hex.DecodeString(params["data"].(string))
				outer, _ := readWireMessage(data)
				body, _ := dailyShareMessage(outer, 4)
				friend, _ := dailyShareMessage(body, 4)
				if wireNumber(body, 1) != 6400 || wireText(body, 2) != "self-pet" || wireText(friend, 1) != "friend-pet" || wireText(friend, 2) != "20002" || wireText(body, 6) != "百业代行" || wireNumber(body, 7) != 6484501 || wireNumber(body, 100) != 2 {
					t.Errorf("incorrect start body: %v", body)
				}
				story := "6400_test"
				if outcome == "missing_story" {
					story = ""
				}
				who := "20002"
				if outcome == "wrong_friend" {
					who = "30003"
				}
				target := appendPacketBytes(appendPacketBytes(nil, 1, "friend-pet"), 2, who)
				status := packetNumber(packetNumber(nil, 1, 51), 3, 600)
				status = appendPacketBytes(status, 6, string(target))
				response := appendPacketBytes(appendPacketBytes(nil, 1, story), 4, string(status))
				packet := packetNumber(packetNumber(nil, 1, 0x975e), 2, 1)
				if outcome == "rejected" {
					packet = packetNumber(packet, 3, 135062)
				}
				packet = appendPacketBytes(packet, 4, string(response))
				return packetReply(req, hex.EncodeToString(packet))
			})
			raw, err := c.StartPetActivity(t.Context(), 10001, "self-pet", "work", "百业代行", 6484501, HireTarget{UIN: "20002", PetID: "friend-pet"})
			if (err == nil) != (outcome == "ok") || writes != 1 {
				t.Fatalf("writes=%d err=%v receipt=%s", writes, err, raw)
			}
			if outcome == "rejected" {
				var actionErr *ActionError
				if !errors.As(err, &actionErr) || actionErr.Code != 135062 {
					t.Fatalf("rejection code was lost: %v", err)
				}
			}
		})
	}
}
