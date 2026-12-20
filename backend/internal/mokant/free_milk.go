package mokant

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

const (
	freeMilkPanelService = 0x9e9c
	freeMilkGiftID       = 10001
	adMilkGiftID         = 10002
)

type FreeMilkState struct {
	Claimed        bool
	Eligible       bool
	RewardQuantity int
	giftKey        string
}

func (c *Client) GetFreeMilkState(ctx context.Context, selfID int64, petID string) (FreeMilkState, error) {
	return c.getMilkState(ctx, selfID, petID, freeMilkGiftID)
}

func (c *Client) GetAdMilkState(ctx context.Context, selfID int64, petID string) (FreeMilkState, error) {
	return c.getMilkState(ctx, selfID, petID, adMilkGiftID)
}

func (c *Client) getMilkState(ctx context.Context, selfID int64, petID string, giftID uint64) (FreeMilkState, error) {
	packet, err := c.welfarePacket(ctx, selfID, freeMilkPanelService, 1, appendPacketBytes(nil, 1, petID))
	if err != nil {
		return FreeMilkState{}, err
	}
	body, _ := packet.field(4)
	panel, err := readWireMessage(body.bytes)
	if err != nil {
		return FreeMilkState{}, err
	}
	for _, record := range panel[1] {
		if record.wire != 2 {
			return FreeMilkState{}, errWelfarePacket
		}
		entry, err := readWireMessage(record.bytes)
		if err != nil {
			return FreeMilkState{}, err
		}
		id, _ := entry.field(1)
		if id.wire != 0 || id.value != giftID {
			continue
		}
		status, present := entry.field(9)
		if !present || status.wire != 0 {
			return FreeMilkState{}, errWelfarePacket
		}
		state := FreeMilkState{Claimed: status.value == 2}
		if giftID == adMilkGiftID {
			title, _ := entry.field(2)
			name, amount, _ := strings.Cut(string(title.bytes), "x")
			if quantity, err := strconv.Atoi(strings.TrimSpace(amount)); strings.TrimSpace(name) == "高钙奶" && err == nil && quantity > 0 {
				state.RewardQuantity = quantity
			}
		}
		if state.Claimed {
			return state, nil
		}
		claimed, _ := entry.field(10)
		remaining, _ := entry.field(11)
		giftKey, _ := entry.field(7)
		key := strings.TrimSpace(string(giftKey.bytes))
		eligible := status.value == 1 && claimed.wire == 0 && claimed.value == 0 &&
			remaining.wire == 0 && int64(remaining.value) > 0
		if giftID == freeMilkGiftID {
			eligible = eligible && giftKey.wire == 2 && key != ""
		}
		state.Eligible, state.giftKey = eligible, key
		return state, nil
	}
	return FreeMilkState{}, errWelfarePacket
}

// ClaimFreeMilk submits the grant using the gift key supplied by the welfare panel.
func (c *Client) ClaimFreeMilk(ctx context.Context, selfID int64, state FreeMilkState) (bool, error) {
	if !state.Eligible || state.giftKey == "" {
		return false, ErrActionNotSent
	}
	request, err := json.Marshal(struct {
		SubActId   string
		ActReqData string
		ExtInfo    map[string]string
		ClientPlat int
	}{state.giftKey, "{}", map[string]string{"0": "1", "2": "1"}, 1})
	if err != nil {
		return false, ErrActionNotSent
	}
	raw, err := c.Action(ctx, "send_packet", map[string]any{
		"self_id": selfID,
		"cmd":     "MQUpdateSvc_com_qq_vip.web.OidbSvcTrpcJsapiTcp.0x9377_0",
		"data":    hex.EncodeToString(appendPacketBytes(nil, 3, string(request))),
		"rsp":     true,
	})
	if err != nil {
		return false, err
	}
	var encoded string
	if json.Unmarshal(raw, &encoded) != nil {
		return false, errWelfarePacket
	}
	data, err := hex.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return false, errWelfarePacket
	}
	packet, err := readWireMessage(data)
	if err != nil {
		return false, err
	}
	ret, present := packet.field(3)
	payload, _ := packet.field(4)
	var reply struct {
		Code *int
		Data json.RawMessage
	}
	if !present || ret.wire != 0 || ret.value != 0 || payload.wire != 2 ||
		json.Unmarshal(payload.bytes, &reply) != nil || reply.Code == nil || *reply.Code != 0 {
		return false, errWelfarePacket
	}
	var wrapped string
	if json.Unmarshal(reply.Data, &wrapped) == nil {
		reply.Data = json.RawMessage(wrapped)
	}
	var receipt struct {
		BillNo string `json:"bill_no"`
		Op     []struct {
			Packet []struct {
				Widgets []struct{ Name string }
			}
		}
	}
	if json.Unmarshal(reply.Data, &receipt) != nil {
		return false, errWelfarePacket
	}
	if strings.TrimSpace(receipt.BillNo) != "" {
		return true, nil
	}
	for _, op := range receipt.Op {
		for _, packet := range op.Packet {
			for _, widget := range packet.Widgets {
				if strings.TrimSpace(widget.Name) == "高钙奶" {
					return true, nil
				}
			}
		}
	}
	return false, errWelfarePacket
}
