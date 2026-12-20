package mokant
import("context";"encoding/json";"encoding/hex";"errors";"fmt";"strings";"math")
func (c *Client) SendPacket(ctx context.Context, selfID int64, cmd, data string, waitRsp bool) (json.RawMessage, error) {
	route := c
	if c.manager != nil {
		var err error
		route, err = c.manager.ClientForQQ(ctx, selfID)
		if err != nil {
			return nil, ErrNotConnected
		}
	}
	return route.rawPetAction(ctx, "send_packet", map[string]any{
		"self_id":     selfID,
		"protocol_id": route.resolveProtocolID(ctx, selfID),
		"cmd":         cmd,
		"data":        data,
		"rsp":         waitRsp,
	})
}

 
 
 
func oidbPacket(command, subCommand uint32, body []byte) string {
	buf := make([]byte, 0, len(body)+16)
	buf = append(buf, 0x08)
	buf = appendUvarint(buf, uint64(command))
	buf = append(buf, 0x10)
	buf = appendUvarint(buf, uint64(subCommand))
	if len(body) > 0 {
		buf = append(buf, 0x22)
		buf = appendUvarint(buf, uint64(len(body)))
		buf = append(buf, body...)
	}
	return strings.ToUpper(hex.EncodeToString(buf))
}

func appendUvarint(buf []byte, value uint64) []byte {
	for value >= 0x80 {
		buf = append(buf, byte(value)|0x80)
		value >>= 7
	}
	return append(buf, byte(value))
}

func dailyShareOIDB(body []byte, cmd, sub uint32) string {
	return oidbPacket(cmd, sub, body)
}

 
func dailyShareResultBody(packet []byte) ([]byte, error) {
	for _, field := range readProtoFields(packet) {
		if field.number == 3 && (field.bytes != nil || field.varint != 0) {
			if field.bytes != nil {
				return nil, fmt.Errorf("服务端拒绝：%s", string(field.bytes))
			}
			return nil, fmt.Errorf("服务端拒绝（错误码 %d）", int64(field.varint))
		}
	}
	body := milkBytes(packet, 4)
	if len(body) == 0 {
		return nil, errors.New("回包业务体为空")
	}
	return body, nil
}

func (c *Client) SendDailyShareArk(ctx context.Context, selfID, targetUserID int64, card map[string]any) (json.RawMessage, error) {
	return c.SendFriendArk(ctx, selfID, c.resolveProtocolID(ctx, selfID), targetUserID, card)
}

 
func packetPayload(raw json.RawMessage) ([]byte, error) {
	var outer struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, err
	}
	var hexText string
	if json.Unmarshal(outer.Data, &hexText) != nil {
		var inner struct {
			Data string `json:"data"`
		}
		if err := json.Unmarshal(outer.Data, &inner); err != nil {
			return nil, err
		}
		hexText = inner.Data
	}
	if strings.TrimSpace(hexText) == "" {
		return nil, errors.New("返回为空")
	}
	payload, err := hex.DecodeString(hexText)
	if err != nil {
		return nil, fmt.Errorf("返回解码失败: %w", err)
	}
	return payload, nil
}

 
 
 
 
func milkNumber(data []byte, n int) int64 {
	value := int64(-1)
	for _, f := range readProtoFields(data) {
		if f.number != n {
			continue
		}
		if f.bytes != nil || f.varint > math.MaxInt64 || value >= 0 {
			return -1
		}
		value = int64(f.varint)
	}
	return value
}
func milkBytes(data []byte, n int) []byte {
	var result []byte
	for _, f := range readProtoFields(data) {
		if f.number == n {
			if result != nil || f.bytes == nil {
				return nil
			}
			result = f.bytes
		}
	}
	return result
}
func appendPBKey(buf []byte, field, wire int) []byte {
	return appendUvarint(buf, uint64(field)<<3|uint64(wire))
}

func appendPBVarintField(buf []byte, field int, value uint64) []byte {
	buf = appendPBKey(buf, field, 0)
	return appendUvarint(buf, value)
}

func appendPBStringField(buf []byte, field int, value string) []byte {
	buf = appendPBKey(buf, field, 2)
	buf = appendUvarint(buf, uint64(len(value)))
	return append(buf, value...)
}

func appendPBBytesField(buf []byte, field int, value []byte) []byte {
	buf = appendPBKey(buf, field, 2)
	buf = appendUvarint(buf, uint64(len(value)))
	return append(buf, value...)
}

 
type protoField struct {
	number int
	varint uint64
	bytes  []byte
}

func readProtoFields(data []byte) []protoField {
	fields := make([]protoField, 0, 8)
	for i := 0; i < len(data); {
		key, next, ok := readProtoVarint(data, i)
		if !ok {
			return fields
		}
		i = next
		number, wire := int(key>>3), key&7
		if number <= 0 {
			return fields
		}
		switch wire {
		case 0:
			value, next, ok := readProtoVarint(data, i)
			if !ok {
				return fields
			}
			fields = append(fields, protoField{number: number, varint: value})
			i = next
		case 2:
			length, next, ok := readProtoVarint(data, i)
			if !ok || length > uint64(len(data)-next) {
				return fields
			}
			fields = append(fields, protoField{number: number, bytes: data[next : next+int(length)]})
			i = next + int(length)
		case 5:
			if i+4 > len(data) {
				return fields
			}
			i += 4
		case 1:
			if i+8 > len(data) {
				return fields
			}
			i += 8
		default:
			return fields
		}
	}
	return fields
}

func readProtoVarint(data []byte, i int) (uint64, int, bool) {
	var value uint64
	var shift uint
	for {
		if i >= len(data) || shift > 63 {
			return 0, i, false
		}
		b := data[i]
		i++
		value |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return value, i, true
		}
		shift += 7
	}
}

func (c *Client) PetOperation(ctx context.Context, selfID int64, operation string, request map[string]any) (json.RawMessage, error) {
	route := c
	if c.manager != nil {
		var err error
		route, err = c.manager.ClientForQQ(ctx, selfID)
		if err != nil {
			return nil, ErrNotConnected
		}
	}
	params := map[string]any{
		"self_id":     selfID,
		"protocol_id": route.resolveProtocolID(ctx, selfID),
		"operation":   operation,
	}
	if request != nil {
		params["request"] = request
	}
	raw, err := route.rawPetAction(ctx, "qqpet_operation", params)
	if err != nil {
		return nil, err
	}
	return petOperationResponse(raw), nil
}

 
 
func petOperationResponse(raw json.RawMessage) json.RawMessage {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return raw
	}
	if value, ok := root["response"]; ok && len(value) > 0 && string(value) != "null" {
		return value
	}
	if data, ok := root["data"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(data, &inner) == nil {
			if value, ok := inner["response"]; ok && len(value) > 0 && string(value) != "null" {
				return value
			}
		}
	}
	return raw
}


func businessBodyFromPacket(packet []byte, allowEmpty bool) ([]byte, error) {
	for _, field := range readProtoFields(packet) {
		if field.number == 3 && (field.bytes != nil || field.varint != 0) {
			if field.bytes != nil {
				return nil, fmt.Errorf("服务端拒绝：%s", string(field.bytes))
			}
			return nil, fmt.Errorf("服务端拒绝（错误码 %d）", int64(field.varint))
		}
	}
	body := milkBytes(packet, 4)
	if len(body) == 0 && !allowEmpty {
		return nil, errors.New("回包业务体为空")
	}
	return body, nil
}

 
