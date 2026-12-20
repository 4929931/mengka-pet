package mokant

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func packetNumber(b []byte, field, value uint64) []byte {
	b = binary.AppendUvarint(b, field<<3)
	return binary.AppendUvarint(b, value)
}
func wireNumber(m wireMessage, n uint64) uint64 { f, _ := m.field(n); return f.value }
func wireText(m wireMessage, n uint64) string   { f, _ := m.field(n); return string(f.bytes) }
func packetBody(p wireMessage, err error) (wireMessage, error) {
	if err != nil {
		return nil, err
	}
	return dailyShareMessage(p, 4)
}

type NativeCareState struct{ Hunger, Cleanliness float64 }

func (c *Client) GetNativeCareState(ctx context.Context, selfID int64, petID string) (NativeCareState, error) {
	p, e := c.welfarePacket(ctx, selfID, 0x96f2, 1, packetNumber(appendPacketBytes(nil, 1, petID), 99, 0))
	body, e := packetBody(p, e)
	if e != nil {
		return NativeCareState{}, e
	}
	vitals, e := dailyShareMessage(body, 1)
	if e != nil {
		return NativeCareState{}, e
	}
	result := NativeCareState{}
	for i, dst := range []*float64{&result.Hunger, &result.Cleanliness} {
		metric, err := dailyShareMessage(vitals, uint64(i+2))
		if err != nil {
			return result, err
		}
		maximum, known := metric.field(2)
		if !known || maximum.wire != 5 || len(maximum.bytes) != 4 || wireNumber(metric, 6) != []uint64{3, 5}[i] {
			return result, errWelfarePacket
		}
		f, present := metric.field(3)
		if present {
			if f.wire != 5 || len(f.bytes) != 4 {
				return result, errWelfarePacket
			}
			*dst = float64(math.Float32frombits(binary.LittleEndian.Uint32(f.bytes)))
		}
		if math.IsNaN(*dst) || math.IsInf(*dst, 0) || *dst < 0 || *dst > 100 {
			return result, errWelfarePacket
		}
	}
	return result, nil
}

// The service computes item consumption from current deficits. No captured count
// (field 3) is replayed and no purchase/configuration request is sent here.
func (c *Client) NativeOneClickCare(ctx context.Context, selfID int64, petID string) error {
	if strings.TrimSpace(petID) == "" {
		return ErrActionNotSent
	}
	b := appendPacketBytes(nil, 1, petID)
	b = packetNumber(b, 2, 3)
	b = packetNumber(b, 5, 4)
	b = packetNumber(b, 6, 5)
	p, e := c.welfarePacket(ctx, selfID, 0x9b80, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return e
	}
	if wireNumber(body, 1) != 1 {
		return fmt.Errorf("一键照顾回执未确认")
	}
	return nil
}

type WorkCoffeeState struct {
	StoryID         string
	ItemID, Stock   uint64
	Available, Used bool
}

type NativeCoinBag struct {
	ID, OwnerPetID        string
	Expires               uint64
	Status                uint64
	TotalTimes, LeftTimes uint64
	OpenedByMe            bool
}

func (c *Client) GetNativeCoinBag(ctx context.Context, selfID int64, petID string) (NativeCoinBag, error) {
	b := appendPacketBytes(nil, 1, petID)
	b = appendPacketBytes(b, 2, string([]byte{14}))
	p, e := c.welfarePacket(ctx, selfID, 0x9acb, 0, b)
	body, e := packetBody(p, e)
	if e != nil {
		return NativeCoinBag{}, e
	}
	for _, row := range body[1] {
		entry, e := readWireMessage(row.bytes)
		if e != nil {
			return NativeCoinBag{}, e
		}
		if wireNumber(entry, 1) != 14 {
			continue
		}
		if field, ok := entry.field(2); !ok || (field.wire == 2 && len(field.bytes) == 0) {
			return NativeCoinBag{}, nil
		}
		data, e := dailyShareMessage(entry, 2)
		if e != nil {
			return NativeCoinBag{}, e
		}
		bag := NativeCoinBag{ID: wireText(data, 1), OwnerPetID: wireText(data, 7), Expires: wireNumber(data, 3), Status: wireNumber(data, 5)}
		bag.TotalTimes, bag.LeftTimes = wireNumber(data, 13), wireNumber(data, 14)
		bag.OpenedByMe = wireNumber(data, 30) == 1
		if bag.ID != "" && bag.OwnerPetID != petID {
			return NativeCoinBag{}, fmt.Errorf("福袋所属宠物不匹配")
		}
		return bag, nil
	}
	return NativeCoinBag{}, nil
}
func (c *Client) CheckNativeCoinBag(ctx context.Context, selfID int64, myPetID, ownerPetID, bagID string) error {
	b := appendPacketBytes(nil, 1, myPetID)
	b = appendPacketBytes(b, 2, ownerPetID)
	b = appendPacketBytes(b, 3, bagID)
	b = packetNumber(b, 11, 1)
	p, e := c.welfarePacket(ctx, selfID, 0x9d70, 0, b)
	body, e := packetBody(p, e)
	if e != nil {
		return e
	}
	detail, e := dailyShareMessage(body, 1)
	if e != nil {
		return e
	}
	data, e := dailyShareMessage(detail, 1)
	if e != nil {
		return e
	}
	if wireText(data, 1) != bagID || wireText(data, 7) != ownerPetID {
		return fmt.Errorf("当前福袋详情不匹配")
	}
	return nil
}

func (c *Client) GetWorkCoffee(ctx context.Context, selfID int64, petID string) (WorkCoffeeState, error) {
	result := WorkCoffeeState{}
	b := packetNumber(nil, 1, 6000)
	b = appendPacketBytes(b, 2, petID)
	b = packetNumber(b, 100, 2)
	p, e := c.welfarePacket(ctx, selfID, 0x975c, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return result, e
	}
	result.StoryID = wireText(body, 3)
	if !strings.HasPrefix(result.StoryID, "6400_") || wireNumber(body, 4) != 7 {
		return result, nil
	}
	return c.getWorkCoffeeProcess(ctx, selfID, petID, result.StoryID)
}
func (c *Client) getWorkCoffeeProcess(ctx context.Context, selfID int64, petID, storyID string) (WorkCoffeeState, error) {
	result := WorkCoffeeState{StoryID: storyID}
	b := appendPacketBytes(nil, 1, storyID)
	b = appendPacketBytes(b, 2, petID)
	b = packetNumber(b, 100, 2)
	p, e := c.welfarePacket(ctx, selfID, 0x975f, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return result, e
	}
	if wireNumber(body, 5) != 6400 || wireNumber(body, 3) != 7 {
		return result, nil
	}
	options, e := dailyShareMessage(body, 16)
	if e != nil {
		return result, nil
	}
	for _, row := range options[2] {
		option, err := readWireMessage(row.bytes)
		if err != nil {
			return result, err
		}
		// Only the coffee identified in the capture, never an arbitrary offered item.
		if wireNumber(option, 7) != 357 {
			continue
		}
		result.ItemID = 357
		result.Used = wireNumber(option, 3) == 2 || wireNumber(option, 5) == 1
		item, err := dailyShareMessage(option, 1)
		if err != nil {
			return result, err
		}
		shop, err := dailyShareMessage(item, 8)
		if err != nil {
			return result, err
		}
		owned, err := dailyShareMessage(shop, 2)
		if err != nil {
			return result, err
		}
		result.Stock = wireNumber(owned, 5)
		result.Available = !result.Used && wireNumber(option, 2) == 1 && wireNumber(option, 4) == 1 && wireNumber(owned, 3) == 1 && result.Stock > 0
		return result, nil
	}
	return result, nil
}
func (c *Client) UseWorkCoffee(ctx context.Context, selfID int64, petID string, state WorkCoffeeState) error {
	if petID == "" || !state.Available || state.ItemID != 357 || !strings.HasPrefix(state.StoryID, "6400_") {
		return ErrActionNotSent
	}
	nonce := make([]byte, 12)
	if _, e := rand.Read(nonce); e != nil {
		return e
	}
	requestID := strconv.FormatInt(time.Now().UnixMilli(), 10) + "_" + hex.EncodeToString(nonce)
	b := appendPacketBytes(nil, 1, petID)
	b = appendPacketBytes(b, 2, state.StoryID)
	b = packetNumber(b, 3, state.ItemID)
	item := packetNumber(nil, 1, state.ItemID)
	item = packetNumber(item, 2, 1)
	item = packetNumber(item, 3, 1)
	b = appendPacketBytes(b, 4, string(item))
	b = appendPacketBytes(b, 5, requestID)
	p, e := c.welfarePacket(ctx, selfID, 0x9d9e, 0, b)
	body, e := packetBody(p, e)
	if e != nil {
		return e
	}
	receipt, e := dailyShareMessage(body, 1)
	if e != nil {
		return e
	}
	if wireNumber(receipt, 1) != 357 || wireNumber(receipt, 2) != 1 || wireNumber(receipt, 3)+1 != state.Stock {
		return fmt.Errorf("咖啡库存变化未确认")
	}
	after, e := c.getWorkCoffeeProcess(ctx, selfID, petID, state.StoryID)
	if e != nil {
		return e
	}
	if !after.Used || after.Stock+1 != state.Stock {
		return fmt.Errorf("打工咖啡效果未确认")
	}
	return nil
}

func (c *Client) GetCoinBagArk(ctx context.Context, selfID int64, ownerPetID, ownerQQ, bagID string) (map[string]any, error) {
	if ownerPetID == "" || ownerQQ == "" || bagID == "" {
		return nil, ErrActionNotSent
	}
	b := appendPacketBytes(nil, 1, "com.tencent.tuwen.lua")
	b = appendPacketBytes(b, 2, "ai_app_center.QQ_PET")
	b = packetNumber(b, 3, 1)
	details := appendPacketBytes(nil, 1, ownerPetID)
	details = appendPacketBytes(details, 2, bagID)
	details = appendPacketBytes(details, 3, ownerQQ)
	b = appendPacketBytes(b, 11, string(details))
	p, e := c.welfarePacket(ctx, selfID, 0x9ae7, 0, b)
	body, e := packetBody(p, e)
	if e != nil {
		return nil, e
	}
	var card map[string]any
	if json.Unmarshal([]byte(wireText(body, 1)), &card) != nil || card["app"] == nil {
		return nil, errWelfarePacket
	}
	return card, nil
}
func (c *Client) ReportCoinBagShare(ctx context.Context, selfID int64, ownerPetID, bagID string) (uint64, error) {
	if ownerPetID == "" || bagID == "" {
		return 0, ErrActionNotSent
	}
	b := appendPacketBytes(nil, 1, ownerPetID)
	event := packetNumber(nil, 1, 1000)
	event = packetNumber(event, 2, 1100)
	event = packetNumber(event, 3, 1110)
	b = appendPacketBytes(b, 3, string(event))
	var extra []byte
	for _, kv := range [][2]string{{"to_uin", strconv.FormatInt(selfID, 10)}, {"channel", "qq_friend"}, {"coinbag_id", bagID}} {
		pair := appendPacketBytes(nil, 1, kv[0])
		pair = appendPacketBytes(pair, 2, kv[1])
		extra = appendPacketBytes(extra, 3, string(pair))
	}
	b = appendPacketBytes(b, 5, string(extra))
	b = packetNumber(b, 99, 0)
	p, e := c.welfarePacket(ctx, selfID, 0x96a6, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return 0, e
	}
	reward, ok := body.field(3)
	if !ok || reward.wire != 0 || reward.value == 0 {
		return 0, fmt.Errorf("福袋分享未确认获得金币")
	}
	return reward.value, nil
}
