package mokant

import "testing"

func TestBoostInventoryPreservesZeroAndRejectsMalformedCount(t *testing.T) {
	for _, count := range []uint64{0, 38} {
		owned := packetNumber(nil, 3, 1)
		if count > 0 {
			owned = packetNumber(owned, 5, count)
		}
		shop := appendPacketBytes(nil, 2, string(owned))
		item := appendPacketBytes(nil, 7, "高钙奶")
		item = appendPacketBytes(item, 8, string(shop))
		body, _ := readWireMessage(appendPacketBytes(nil, 2, string(item)))
		stocks, err := parseBoostStocks(body)
		got, exists := stocks["高钙奶"]
		if err != nil || !exists || got != count {
			t.Fatalf("stock=%v, err=%v", stocks, err)
		}
	}
	owned := appendPacketBytes(nil, 5, "invalid")
	shop := appendPacketBytes(nil, 2, string(owned))
	item := appendPacketBytes(nil, 7, "高钙奶")
	item = appendPacketBytes(item, 8, string(shop))
	body, _ := readWireMessage(appendPacketBytes(nil, 2, string(item)))
	if _, err := parseBoostStocks(body); err == nil {
		t.Fatal("malformed stock treated as zero")
	}
}
