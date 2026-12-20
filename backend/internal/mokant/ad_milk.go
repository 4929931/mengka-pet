package mokant

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

type AdMilkReceipt struct {
	Already                 bool
	StockBefore, StockAfter int
}

func adNumber(data []byte, field, value uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(data, field<<3), value)
}

func adBundle(petID string) []byte {
	data, _ := json.Marshal(map[string]any{"gift_bundle": map[string]string{"gift_id": "10002", "pet_id": petID}, "scene": "gift_bundle"})
	return appendPacketBytes(adNumber(nil, 1, 61), 2, string(data))
}

func (c *Client) adPacket(ctx context.Context, selfID int64, cmd string, data []byte) (wireMessage, error) {
	raw, err := c.Action(ctx, "send_packet", map[string]any{"self_id": selfID, "cmd": cmd, "data": hex.EncodeToString(data), "rsp": true})
	if err != nil {
		return nil, err
	}
	var encoded string
	if json.Unmarshal(raw, &encoded) != nil {
		return nil, fmt.Errorf("%s: expected hex string response", cmd)
	}
	payload, err := hex.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, fmt.Errorf("%s: invalid hex response", cmd)
	}
	fields, err := readWireMessage(payload)
	if err != nil {
		return nil, err
	}
	code, ok := fields.field(1)
	// Protobuf encoders may omit a zero-valued result code. Payload validation
	// below still requires a complete credential or a valid grant receipt.
	if ok && (code.wire != 0 || code.value != 0) {
		return nil, fmt.Errorf("%s: result present=%t wire=%d code=%d", cmd, ok, code.wire, int64(code.value))
	}
	return fields, nil
}

func (c *Client) adMilkStock(ctx context.Context, selfID int64, petID string) (int, error) {
	packet, err := c.welfarePacket(ctx, selfID, 0x9bd6, 1, adNumber(appendPacketBytes(nil, 1, petID), 2, 356))
	if err != nil {
		return 0, err
	}
	body, _ := packet.field(4)
	fields, err := readWireMessage(body.bytes)
	if err != nil {
		return 0, err
	}
	for _, record := range fields[2] {
		if record.wire != 2 {
			return 0, errWelfarePacket
		}
		item, err := readWireMessage(record.bytes)
		if err != nil {
			return 0, err
		}
		name, _ := item.field(7)
		if string(name.bytes) != "高钙奶" {
			continue
		}
		packet, ok := item.field(8)
		if !ok || packet.wire != 2 {
			return 0, errWelfarePacket
		}
		details, err := readWireMessage(packet.bytes)
		if err != nil {
			return 0, err
		}
		stats, ok := details.field(2)
		if !ok || stats.wire != 2 {
			return 0, errWelfarePacket
		}
		quantities, err := readWireMessage(stats.bytes)
		if err != nil {
			return 0, err
		}
		count, ok := quantities.field(5)
		if !ok || count.wire != 0 || count.value > math.MaxInt32 {
			return 0, errWelfarePacket
		}
		return int(count.value), nil
	}
	return 0, errWelfarePacket
}

// ClaimAdMilk uses the credential returned by AdvGet and confirms the inventory delta.
// A report is sent at most once; an ambiguous reply must never trigger a write retry.
func (c *Client) ClaimAdMilk(ctx context.Context, selfID int64, petID string) (AdMilkReceipt, error) {
	var result AdMilkReceipt
	state, err := c.GetAdMilkState(ctx, selfID, petID)
	if err != nil {
		return result, err
	}
	if state.Claimed {
		result.Already = true
		return result, nil
	}
	if !state.Eligible {
		return result, ErrActionNotSent
	}
	result.StockBefore, err = c.adMilkStock(ctx, selfID, petID)
	if err != nil {
		return result, err
	}
	err = c.claimRewardAd(ctx, selfID, adBundle(petID), func(ctx context.Context) error {
		state, err = c.GetAdMilkState(ctx, selfID, petID)
		if err != nil {
			return err
		}
		if state.Claimed || !state.Eligible {
			return fmt.Errorf("广告报告前领取资格变化")
		}
		stock, err := c.adMilkStock(ctx, selfID, petID)
		if err != nil {
			return err
		}
		if stock != result.StockBefore {
			return fmt.Errorf("广告报告前库存变化")
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	// busi_buffer is opaque and may omit the bill_no JSON used by examples.
	// Confirm the actual inventory and claimed state instead of assuming its format.
	result.StockAfter, err = c.adMilkStock(ctx, selfID, petID)
	if err != nil {
		return result, err
	}
	if result.StockAfter-result.StockBefore != 3 {
		return result, fmt.Errorf("广告高钙奶库存未确认增加 3 杯")
	}
	state, err = c.GetAdMilkState(ctx, selfID, petID)
	if err != nil {
		return result, err
	}
	if !state.Claimed {
		return result, fmt.Errorf("广告高钙奶领取状态未确认")
	}
	return result, nil
}

// claimRewardAd shares the live credential and report protocol across reward scenes.
// validate must recheck eligibility immediately before the single report.
func (c *Client) claimRewardAd(ctx context.Context, selfID int64, bundle []byte, validate func(context.Context) error) error {
	request := appendPacketBytes(adNumber(adNumber(nil, 1, uint64(selfID)), 3, 7), 7, string(bundle))
	fields, err := c.adPacket(ctx, selfID, "MobileAdv.AdvGet", request)
	if err != nil {
		return err
	}
	credential, ok := fields.field(5)
	if !ok || credential.wire != 2 {
		return fmt.Errorf("AdvGet: credential missing")
	}
	cred, err := readWireMessage(credential.bytes)
	if err != nil {
		return err
	}
	stamp, ok := cred.field(1)
	nonce, nonceOK := cred.field(2)
	signature, sigOK := cred.field(3)
	if !ok || stamp.wire != 0 || !nonceOK || nonce.wire != 0 || !sigOK || signature.wire != 2 || len(signature.bytes) == 0 {
		return fmt.Errorf("AdvGet: credential fields invalid (timestamp=%t nonce=%t signature=%t)", ok, nonceOK, sigOK)
	}
	// The observed protocol uses Unix seconds. Reject unknown units and stale credentials.
	now := time.Now()
	issued := time.Unix(int64(stamp.value), 0)
	if issued.Before(now.Add(-5*time.Minute)) || issued.After(now.Add(time.Minute)) {
		return fmt.Errorf("AdvGet: credential timestamp outside accepted window")
	}
	wait := time.Until(issued.Add(20 * time.Second))
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err = validate(ctx); err != nil {
		return err
	}
	inner := adNumber(bundle, 3, stamp.value)
	// QQ RewardReportInfo: 1 reward_type, 2 reward_item, 3 time,
	// 4 nonce (int32), 5 signature. RewardRspInfo uses field 2 for nonce,
	// but copying that field number into the report corrupts reward_item.
	inner = adNumber(inner, 4, nonce.value)
	inner = appendPacketBytes(inner, 5, string(signature.bytes))
	report := appendPacketBytes(adNumber(adNumber(adNumber(nil, 3, 7), 5, 4), 6, 20), 8, string(inner))
	_, err = c.adPacket(ctx, selfID, "MobileAdv.AdvReport", report)
	if err != nil {
		return err
	}
	return nil
}
