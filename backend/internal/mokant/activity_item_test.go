package mokant

import (
	"encoding/hex"
	"testing"
)

func TestActivityItemsUseCorrectGroupAndProduct(t *testing.T) {
	for _, tc := range []struct {
		name, story string
		group, id   uint64
	}{
		{"高钙奶", "6100_dynamic", 356, 2}, {"咕噜酸奶", "6100_dynamic", 356, 3},
		{"元气美式", "6400_dynamic", 357, 1}, {"波波奶茶", "6400_dynamic", 357, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			used := false
			c := connectedTestClient(t, func(req map[string]any) string {
				params := req["params"].(map[string]any)
				raw, _ := hex.DecodeString(params["data"].(string))
				outer, _ := readWireMessage(raw)
				request, _ := dailyShareMessage(outer, 4)
				var body []byte
				stock := uint64(5)
				if used {
					stock = 4
				}
				switch params["cmd"] {
				case "OidbSvcTrpcTcp.0x975c_1":
					body = appendPacketBytes(nil, 3, tc.story)
				case "OidbSvcTrpcTcp.0x975f_1":
					owned := packetNumber(nil, 3, 1)
					owned = packetNumber(owned, 5, stock)
					shop := appendPacketBytes(nil, 2, string(owned))
					item := packetNumber(nil, 1, tc.id)
					item = appendPacketBytes(item, 7, tc.name)
					item = appendPacketBytes(item, 8, string(shop))
					option := appendPacketBytes(nil, 1, string(item))
					option = packetNumber(option, 2, 1)
					option = packetNumber(option, 4, 45)
					option = packetNumber(option, 7, tc.group)
					options := appendPacketBytes(nil, 2, string(option))
					activity := uint64(6400)
					if tc.group == 356 {
						activity = 6100
					}
					body = packetNumber(nil, 3, 7)
					body = packetNumber(body, 5, activity)
					body = appendPacketBytes(body, 16, string(options))
				case "OidbSvcTrpcTcp.0x9d9e_0":
					detail, _ := dailyShareMessage(request, 4)
					if used || wireText(request, 1) != "dynamic-pet" || wireText(request, 2) != tc.story || wireNumber(request, 3) != tc.group || wireNumber(detail, 1) != tc.group || wireNumber(detail, 2) != tc.id || wireNumber(detail, 3) != 1 || wireText(request, 5) == "" {
						t.Error("incorrect item request")
					}
					used = true
					receipt := packetNumber(nil, 1, tc.group)
					receipt = packetNumber(receipt, 2, tc.id)
					receipt = packetNumber(receipt, 3, 4)
					body = appendPacketBytes(nil, 1, string(receipt))
				default:
					t.Errorf("unexpected command %v", params["cmd"])
				}
				return packetReply(req, hex.EncodeToString(appendPacketBytes(nil, 4, string(body))))
			})
			state, e := c.GetActivityItem(t.Context(), 10001, "dynamic-pet", tc.name)
			if e != nil || !state.Available || state.ID != tc.id {
				t.Fatalf("state=%+v error=%v", state, e)
			}
			if e = c.UseActivityItem(t.Context(), 10001, "dynamic-pet", state); e != nil {
				t.Fatal(e)
			}
			if !used {
				t.Fatal("no item use")
			}
		})
	}
}
