package mokant

import (
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestSnatchCoinBagUsesCapturedProtocol(t *testing.T) {
	for _, owner := range []string{"own", "friend"} {
		t.Run(owner, func(t *testing.T) {
			fixtures := capturedFixtures(t)
			calls := 0
			c := connectedTestClient(t, func(req map[string]any) string {
				calls++
				if req["action"] != "send_packet" {
					t.Error("claim must not call node's pet business action")
				}
				params := req["params"].(map[string]any)
				if params["cmd"] != "OidbSvcTrpcTcp.0x9d71_0" {
					t.Errorf("wrong command %v", params["cmd"])
				}
				b, _ := hex.DecodeString(params["data"].(string))
				packet, _ := readWireMessage(b)
				body, _ := dailyShareMessage(packet, 4)
				if wireText(body, 1) != "dynamic-pet" || wireText(body, 3) != "dynamic-bag" || len(body) != 2 {
					t.Fatal("wrong claimant/bag request")
				}
				return packetReply(req, fixtures["snatch"])
			})
			raw, e := c.SnatchCoinBag(t.Context(), 10001, "dynamic-pet", "dynamic-bag")
			if e != nil {
				t.Fatal(e)
			}
			var response struct {
				Data struct {
					Response struct {
						Info struct {
							Coins string `json:"coins"`
						} `json:"snatch_info"`
					} `json:"response"`
				} `json:"data"`
			}
			if json.Unmarshal(raw, &response) != nil || response.Data.Response.Info.Coins != "4" || calls != 1 {
				t.Fatalf("incorrect receipt %s", raw)
			}
		})
	}
}

func TestSnatchRejectsUnrelatedReceipt(t *testing.T) {
	for _, mismatch := range []string{"bag", "pet", "zero"} {
		t.Run(mismatch, func(t *testing.T) {
			bagID, petID, coins := "dynamic-bag", "dynamic-pet", uint64(4)
			if mismatch == "bag" {
				bagID = "other-bag"
			}
			if mismatch == "pet" {
				petID = "other-pet"
			}
			if mismatch == "zero" {
				coins = 0
			}
			info := packetNumber(appendPacketBytes(nil, 2, petID), 4, coins)
			detail := appendPacketBytes(nil, 1, string(appendPacketBytes(nil, 1, bagID)))
			detail = appendPacketBytes(detail, 2, string(info))
			packet := appendPacketBytes(nil, 4, string(appendPacketBytes(nil, 1, string(detail))))
			c := connectedTestClient(t, func(req map[string]any) string { return packetReply(req, hex.EncodeToString(packet)) })
			if _, e := c.SnatchCoinBag(t.Context(), 10001, "dynamic-pet", "dynamic-bag"); e == nil {
				t.Fatal("unconfirmed claim accepted")
			}
		})
	}
}
