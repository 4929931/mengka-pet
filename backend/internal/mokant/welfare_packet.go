package mokant

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func appendPacketBytes(data []byte, field uint64, value string) []byte {
	data = binary.AppendUvarint(data, (field<<3)|2)
	data = binary.AppendUvarint(data, uint64(len(value)))
	return append(data, value...)
}

func (c *Client) welfarePacket(ctx context.Context, selfID int64, service, kind uint64, body []byte) (wireMessage, error) {
	packet := binary.AppendUvarint([]byte{0x08}, service)
	packet = binary.AppendUvarint(append(packet, 0x10), kind)
	packet = appendPacketBytes(packet, 4, string(body))
	raw, err := c.Action(ctx, "send_packet", map[string]any{
		"self_id": selfID,
		"cmd":     fmt.Sprintf("OidbSvcTrpcTcp.0x%x_%d", service, kind),
		"data":    hex.EncodeToString(packet),
		"rsp":     true,
	})
	if err != nil {
		return nil, err
	}
	return parseWelfarePacket(raw, service, kind)
}

var errWelfarePacket = errors.New("福利回执格式无法确认")

func parseWelfarePacket(raw json.RawMessage, service, kind uint64) (wireMessage, error) {
	var encoded string
	if err := json.Unmarshal(raw, &encoded); err != nil {
		return nil, errWelfarePacket
	}
	payload, err := hex.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(payload) == 0 {
		return nil, errWelfarePacket
	}
	packet, err := readWireMessage(payload)
	if err != nil {
		return nil, err
	}
	if field, present := packet.field(1); present && (field.wire != 0 || field.value != service) {
		return nil, errWelfarePacket
	}
	if field, present := packet.field(2); present && (field.wire != 0 || field.value != kind) {
		return nil, errWelfarePacket
	}
	if result, present := packet.field(3); present {
		if result.wire != 0 {
			return nil, errWelfarePacket
		}
		if result.value != 0 {
			if service == 0x975e {
				return nil, &ActionError{Code: int(result.value), Message: fmt.Sprintf("雇佣开工被拒绝，OIDB errorCode=%d", result.value)}
			}
			return nil, fmt.Errorf("福利请求被拒绝，错误码 %d", result.value)
		}
	}
	if body, present := packet.field(4); present && body.wire != 2 {
		return nil, errWelfarePacket
	}
	return packet, nil
}

type wireField struct {
	wire, value uint64
	bytes       []byte
}

type wireMessage map[uint64][]wireField

func (message wireMessage) field(number uint64) (wireField, bool) {
	values := message[number]
	if len(values) == 0 {
		return wireField{}, false
	}
	return values[len(values)-1], true
}

// Read the wire types used by OIDB, preserving repeated records such as welfare entries.
func readWireMessage(payload []byte) (wireMessage, error) {
	fields := make(wireMessage)
	for len(payload) > 0 {
		tag, n := binary.Uvarint(payload)
		if n <= 0 || tag>>3 == 0 || tag>>3 > (1<<29)-1 {
			return nil, errWelfarePacket
		}
		payload = payload[n:]
		field := wireField{wire: tag & 7}
		switch field.wire {
		case 0:
			field.value, n = binary.Uvarint(payload)
			if n <= 0 {
				return nil, errWelfarePacket
			}
		case 1:
			n = 8
		case 2:
			size, width := binary.Uvarint(payload)
			if width <= 0 || size > uint64(len(payload)-width) {
				return nil, errWelfarePacket
			}
			n = width + int(size)
			field.bytes = payload[width:n]
		case 5:
			n = 4
		default:
			return nil, errWelfarePacket
		}
		if n > len(payload) {
			return nil, errWelfarePacket
		}
		if field.wire == 1 || field.wire == 5 {
			field.bytes = payload[:n]
		}
		fields[tag>>3] = append(fields[tag>>3], field)
		payload = payload[n:]
	}
	return fields, nil
}
