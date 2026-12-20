package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// HirePKPet is obtained from the game's guard/stranger list, not QQ contacts.
type HirePKPet struct {
	QQ    string `json:"qq"`
	PetID string `json:"pet_id"`
	Name  string `json:"name"`
	Price int64  `json:"price"`
}

func hirePKPets(body []byte, field int) []HirePKPet {
	items := []HirePKPet{}
	for _, f := range readProtoFields(body) {
		if f.number != field || f.bytes == nil {
			continue
		}
		brief := milkBytes(f.bytes, 1)
		p := HirePKPet{QQ: string(milkBytes(brief, 5)), PetID: string(milkBytes(brief, 8)), Name: string(milkBytes(brief, 1)), Price: milkNumber(f.bytes, 15)}
		if p.QQ != "" && p.PetID != "" {
			items = append(items, p)
		}
	}
	return items
}

// Empty business bodies are valid for close/release; a missing body is not.
var ErrHirePKGuardLimit = errors.New("所选好友今日被雇次数已达上限（错误码 135076）")
var ErrHirePKRejected = errors.New("雇佣 PK 服务端明确拒绝")

func hirePKResult(packet []byte, command uint32) ([]byte, error) {
	if milkNumber(packet, 1) != int64(command) {
		return nil, errors.New("雇佣 PK 回包命令不匹配")
	}
	for _, f := range readProtoFields(packet) {
		if f.number == 3 && (f.varint != 0 || len(f.bytes) > 0) {
			if command == 0x975e && f.varint == 135076 {
				return nil, ErrHirePKGuardLimit
			}
			if command == 0x975e && f.varint == 135066 {
				return nil, fmt.Errorf("%w：所雇佣好友的保镖体力不足（错误码 135066）", ErrHirePKRejected)
			}
			return nil, fmt.Errorf("%w：错误码 %d %s", ErrHirePKRejected, f.varint, string(f.bytes))
		}
	}
	for _, f := range readProtoFields(packet) {
		if f.number == 4 && f.bytes != nil {
			return f.bytes, nil
		}
	}
	return nil, errors.New("雇佣 PK 回包缺少业务体，结果未确认")
}
func (c *Client) hirePKCall(ctx context.Context, self int64, command, sub uint32, b []byte) ([]byte, error) {
	raw, err := c.SendPacket(ctx, self, fmt.Sprintf("OidbSvcTrpcTcp.0x%x_%d", command, sub), oidbPacket(command, sub, b), true)
	if err != nil {
		return nil, err
	}
	p, err := packetPayload(raw)
	if err != nil {
		return nil, err
	}
	return hirePKResult(p, command)
}

// Field 2 can retain a cursor on the final page; field 3 is the has-more flag.
func hirePKNextPage(body []byte) (string, bool, error) {
	more := christmasNumber(body, 3)
	if more == 0 {
		return "", false, nil
	}
	if more != 1 {
		return "", false, errors.New("雇佣名单分页状态无效")
	}
	next := string(milkBytes(body, 2))
	if next == "" {
		return "", false, errors.New("雇佣名单缺少下一页游标")
	}
	return next, true, nil
}
func hirePKFriendsBody(cursor string) []byte {
	b := appendPBVarintField(nil, 2, 7)
	b = appendPBVarintField(b, 6, 0)
	if cursor != "" {
		b = appendPBStringField(b, 1, cursor)
	}
	return b
}

func (c *Client) GetHirePKFriends(ctx context.Context, self int64) ([]HirePKPet, error) {
	all := []HirePKPet{}
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < 100; page++ {
		b := hirePKFriendsBody(cursor)
		r, err := c.hirePKCall(ctx, self, 0x985d, 0, b)
		if err != nil {
			return nil, err
		}
		// Field 10 may retain the previous guard. Its presence alone does not
		// establish an active hire; the challenge preview validates hire status.
		all = append(all, hirePKPets(r, 1)...)
		next, more, pageErr := hirePKNextPage(r)
		if pageErr != nil {
			return nil, pageErr
		}
		if !more {
			return all, nil
		}
		if next == cursor || seen[next] {
			return nil, errors.New("雇佣名单分页游标重复，未确认完整名单")
		}
		seen[next] = true
		cursor = next
	}
	return nil, errors.New("雇佣好友列表分页超过限制，未确认完整名单")
}
func (c *Client) GetHirePKOpponents(ctx context.Context, self int64) ([]HirePKPet, error) {
	r, err := c.hirePKCall(ctx, self, 0x9c71, 1, appendPBVarintField(nil, 2, 1))
	if err != nil {
		return nil, err
	}
	return hirePKPets(r, 1), nil
}
func hirePKPreviewBody(own, opponent, guard string) []byte {
	b := appendPBVarintField(nil, 1, 6900)
	b = appendPBStringField(b, 2, own)
	b = appendPBStringField(b, 3, opponent)
	b = appendPBStringField(b, 4, guard)
	b = appendPBVarintField(b, 10, 0)
	b = appendPBVarintField(b, 11, 0)
	return appendPBVarintField(b, 100, 2)
}
func (c *Client) PreviewHirePK(ctx context.Context, self int64, own string, opponent, guard HirePKPet) (int64, error) {
	r, err := c.hirePKCall(ctx, self, 0x9ab2, 1, hirePKPreviewBody(own, opponent.PetID, guard.PetID))
	if err != nil {
		return 0, err
	}
	if err := hirePKPreviewRestriction(r); err != nil {
		return 0, err
	}
	g := milkBytes(r, 3)
	brief := milkBytes(milkBytes(g, 1), 1)
	if string(milkBytes(brief, 1)) != guard.PetID {
		return 0, errors.New("挑战预览未确认所选保镖")
	}
	price := milkNumber(g, 3)
	if milkNumber(g, 5) == 1 {
		return 0, errors.New("所选好友已经处于雇佣中，停止新一轮扣费")
	}
	if price <= 0 || price != guard.Price {
		return 0, errors.New("保镖金币价格未确认或已变动")
	}
	return price, nil
}

func hirePKPreviewRestriction(body []byte) error {
	// The preview can succeed at the OIDB level while denying a challenge.
	// Its scene block carries the game's restriction text in field 51.
	scene := milkBytes(body, 1)
	if reason := strings.TrimSpace(string(milkBytes(scene, 51))); reason != "" {
		remaining := strings.TrimSpace(string(milkBytes(scene, 13)))
		if remaining != "" {
			return fmt.Errorf("游戏拒绝挑战：%s（%s）", reason, remaining)
		}
		return fmt.Errorf("游戏拒绝挑战：%s", reason)
	}
	return nil
}
func hirePKStartBody(own string, opponent, guard HirePKPet) []byte {
	b := appendPBVarintField(nil, 1, 6900)
	b = appendPBStringField(b, 2, own)
	o := appendPBStringField(nil, 1, opponent.PetID)
	o = appendPBStringField(o, 2, opponent.QQ)
	b = appendPBBytesField(b, 4, o)
	b = appendPBStringField(b, 5, guard.PetID)
	b = appendPBStringField(b, 6, "PK")
	b = appendPBVarintField(b, 7, 6901)
	return appendPBVarintField(b, 100, 2)
}
func (c *Client) StartHirePK(ctx context.Context, self int64, own string, opponent, guard HirePKPet) (string, error) {
	if own == "" || opponent.PetID == "" || guard.PetID == "" || guard.Price <= 0 {
		return "", errors.New("雇佣 PK 参数不完整")
	}
	r, err := c.hirePKCall(ctx, self, 0x975e, 1, hirePKStartBody(own, opponent, guard))
	if err != nil {
		return "", err
	}
	id := string(milkBytes(r, 1))
	if len(id) < 6 || id[:5] != "6900_" {
		return "", errors.New("雇佣 PK 未返回有效任务 ID，扣费结果待核对")
	}
	return id, nil
}
func hirePKStoryBody(own, story string) []byte {
	b := appendPBStringField(nil, 1, story)
	b = appendPBStringField(b, 2, own)
	return appendPBVarintField(b, 100, 2)
}
func (c *Client) HirePKReady(ctx context.Context, self int64, own, story string) (bool, error) {
	r, err := c.hirePKCall(ctx, self, 0x975f, 1, hirePKStoryBody(own, story))
	if err != nil {
		return false, err
	}
	if len(r) == 0 {
		status, err := c.PetOperation(ctx, self, "pk.status", map[string]any{"pet_id": own, "story_id": story})
		if err != nil {
			return false, fmt.Errorf("原始 PK 状态为空，节点状态查询失败：%w", err)
		}
		return hirePKOperationReady(status, own, story)
	}
	return hirePKRawReady(r)
}

func hirePKOperationReady(raw json.RawMessage, own, story string) (bool, error) {
	var status struct {
		Known    bool   `json:"status_known"`
		Finished *bool  `json:"finished"`
		PetID    string `json:"pet_id"`
		StoryID  string `json:"story_id"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return false, fmt.Errorf("节点 PK 状态解析失败：%w", err)
	}
	if !status.Known || status.Finished == nil || status.PetID != own || status.StoryID != story {
		return false, errors.New("节点未确认当前宠物和任务的 PK 状态，暂不结算")
	}
	return *status.Finished, nil
}

func hirePKRawReady(r []byte) (bool, error) {
	if milkNumber(r, 5) != 6900 {
		return false, errors.New("回包未确认 PK 任务类型，暂不结算")
	}
	// Protobuf omits zero-valued counters in the finished response.
	values := map[int]int64{2: 0, 3: 0}
	seen := map[int]bool{}
	for _, f := range readProtoFields(r) {
		if f.number != 2 && f.number != 3 {
			continue
		}
		if seen[f.number] || f.bytes != nil {
			return false, errors.New("PK 进度字段无效，暂不结算")
		}
		seen[f.number] = true
		values[f.number] = int64(f.varint)
	}
	return values[2] == 0 && values[3] == 0, nil
}
func (c *Client) SettleHirePK(ctx context.Context, self int64, own, story string) (string, error) {
	b := appendPBStringField(nil, 1, story)
	b = appendPBVarintField(b, 2, 6000)
	b = appendPBStringField(b, 3, own)
	b = appendPBVarintField(b, 4, 0)
	b = appendPBVarintField(b, 100, 2)
	r, err := c.hirePKCall(ctx, self, 0x9760, 1, b)
	if err != nil {
		return "", err
	}
	if len(milkBytes(r, 1)) == 0 {
		return "", errors.New("雇佣 PK 结算结果缺失")
	}
	return string(milkBytes(r, 12)), nil
}
func (c *Client) CloseHirePK(ctx context.Context, self int64, own, story string) error {
	b := appendPBVarintField(nil, 1, 6000)
	b = appendPBStringField(b, 2, story)
	b = appendPBStringField(b, 3, own)
	b = appendPBVarintField(b, 100, 2)
	_, err := c.hirePKCall(ctx, self, 0x975b, 1, b)
	return err
}
func (c *Client) ReleaseHirePK(ctx context.Context, self int64, own, guard string) error {
	b := appendPBStringField(nil, 1, own)
	b = appendPBStringField(b, 2, guard)
	_, err := c.hirePKCall(ctx, self, 0x9bb3, 0, b)
	return err
}

func ValidHirePKQQ(qq string) bool {
	n, e := strconv.ParseInt(qq, 10, 64)
	return e == nil && n > 0 && len(qq) >= 5
}
