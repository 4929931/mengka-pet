package mokant

import (
	"context"
	"encoding/json"
	"strconv"
)

const (
	dailySharePanelService  = 0x9f34
	dailyShareCardService   = 0x9ef4
	dailyShareReportService = 0x9ef5
	dailyShareClaimService  = 0x9ef6
)

type DailySharePanel struct {
	ShareKey     string
	ButtonStatus uint64
}

type DailyShareArk struct {
	Card       map[string]any
	ShareToken string
}

func (c *Client) GetDailySharePanel(ctx context.Context, selfID int64) (DailySharePanel, error) {
	packet, err := c.welfarePacket(ctx, selfID, dailySharePanelService, 1, []byte{0x08, 0x01})
	if err != nil {
		return DailySharePanel{}, err
	}
	return decodeDailySharePanel(packet)
}

func (c *Client) GetDailyShareArk(ctx context.Context, selfID int64, shareKey string) (DailyShareArk, error) {
	if shareKey == "" {
		return DailyShareArk{}, ErrActionNotSent
	}
	packet, err := c.welfarePacket(ctx, selfID, dailyShareCardService, 1, appendPacketBytes(nil, 1, shareKey))
	if err != nil {
		return DailyShareArk{}, err
	}
	body, err := dailyShareMessage(packet, 4)
	if err != nil {
		return DailyShareArk{}, err
	}
	cardField, _ := body.field(2)
	token, _ := body.field(3)
	var card map[string]any
	if cardField.wire != 2 || json.Unmarshal(cardField.bytes, &card) != nil || card["app"] == nil || token.wire != 2 || len(token.bytes) == 0 {
		return DailyShareArk{}, errWelfarePacket
	}
	return DailyShareArk{Card: card, ShareToken: string(token.bytes)}, nil
}

func (c *Client) ReportDailyShare(ctx context.Context, selfID int64, shareToken string) (DailySharePanel, error) {
	if shareToken == "" {
		return DailySharePanel{}, ErrActionNotSent
	}
	body := appendPacketBytes(nil, 1, shareToken)
	body = appendPacketBytes(body, 2, strconv.FormatInt(selfID, 10))
	packet, err := c.welfarePacket(ctx, selfID, dailyShareReportService, 1, append(body, 0x20, 0x01))
	if err != nil {
		return DailySharePanel{}, err
	}
	return decodeDailySharePanel(packet)
}

// ClaimDailyShare submits the separate claim request once. A successful packet
// alone is not a reward receipt; the caller must confirm the panel afterward.
func (c *Client) ClaimDailyShare(ctx context.Context, selfID int64) error {
	_, err := c.welfarePacket(ctx, selfID, dailyShareClaimService, 1, nil)
	return err
}

func decodeDailySharePanel(packet wireMessage) (DailySharePanel, error) {
	body, err := dailyShareMessage(packet, 4)
	if err != nil {
		return DailySharePanel{}, err
	}
	panel, err := dailyShareMessage(body, 1)
	if err != nil {
		return DailySharePanel{}, err
	}
	button, err := dailyShareMessage(panel, 4)
	if err != nil {
		return DailySharePanel{}, err
	}
	status, hasStatus := button.field(1)
	text, _ := button.field(2)
	if status.wire != 0 || (!hasStatus && (text.wire != 2 || len(text.bytes) == 0)) {
		return DailySharePanel{}, errWelfarePacket
	}
	key, _ := panel.field(1)
	return DailySharePanel{ShareKey: string(key.bytes), ButtonStatus: status.value}, nil
}

func dailyShareMessage(message wireMessage, number uint64) (wireMessage, error) {
	field, ok := message.field(number)
	if !ok || field.wire != 2 || len(field.bytes) == 0 {
		return nil, errWelfarePacket
	}
	return readWireMessage(field.bytes)
}
