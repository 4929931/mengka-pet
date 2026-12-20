package mokant

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
)

type PetCarePreview struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Items       string `json:"items"`
}

// GetPetCarePreview reads the game's own-pet care dialog.
func (c *Client) GetPetCarePreview(ctx context.Context, selfID int64, petID string) (PetCarePreview, error) {
	return c.getCarePreview(ctx, selfID, petID, 3)
}

func (c *Client) GetFriendCarePreview(ctx context.Context, selfID int64, petID string) (PetCarePreview, error) {
	return c.getCarePreview(ctx, selfID, petID, 4)
}

func (c *Client) getCarePreview(ctx context.Context, selfID int64, petID string, section uint64) (PetCarePreview, error) {
	request := appendPacketBytes(nil, 1, petID)
	request = binary.AppendUvarint(append(request, 0x10), 4)
	packet, err := c.welfarePacket(ctx, selfID, 0x9b7f, 1, request)
	if err != nil {
		return PetCarePreview{}, err
	}
	return parseCarePreviewSection(packet, section)
}

func parseCarePreviewSection(packet wireMessage, section uint64) (PetCarePreview, error) {
	const unrecognized = "原生护理说明格式无法确认"
	payload, _ := packet.field(4)
	body, err := readWireMessage(payload.bytes)
	if err != nil {
		return PetCarePreview{}, errors.New(unrecognized)
	}
	// The response has separate descriptions for own-pet care and friend care.
	own, _ := body.field(section)
	dialog, err := readWireMessage(own.bytes)
	if err != nil {
		return PetCarePreview{}, errors.New(unrecognized)
	}
	title, _ := dialog.field(3)
	description, _ := dialog.field(4)
	items, _ := dialog.field(5)
	if title.wire != 2 || description.wire != 2 || items.wire != 2 ||
		strings.TrimSpace(string(description.bytes)) == "" {
		return PetCarePreview{}, errors.New(unrecognized)
	}
	return PetCarePreview{string(title.bytes), string(description.bytes), string(items.bytes)}, nil
}
