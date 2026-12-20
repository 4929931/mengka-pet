package mokant

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

 
 
 
const noticeListCmd = "OidbSvcTrpcTcp.0x994a_1"

 
type HiredNotice struct {
	Employer string `json:"employer"`
	AtMillis int64  `json:"at_millis"`
	Scene    int64  `json:"scene"`
}

 
func (c *Client) FetchHiredNotices(ctx context.Context, selfID int64) ([]HiredNotice, error) {
	raw, err := c.SendPacket(ctx, selfID, noticeListCmd, oidbPacket(0x994a, 1, nil), true)
	if err != nil {
		return nil, err
	}
	payload, err := packetPayload(raw)
	if err != nil {
		return nil, err
	}
	body, err := businessBodyFromPacket(payload, true)
	if err != nil {
		return nil, err
	}
	return ParseHiredNotices(body), nil
}

 
 
func ParseHiredNotices(body []byte) []HiredNotice {
	if len(body) == 0 {
		return nil
	}
	notices := make([]HiredNotice, 0, 4)
	for _, entry := range readProtoFields(body) {
		if entry.number != 1 || entry.bytes == nil {
			continue
		}
		var (
			nick    string
			rawTS   int64
			scene   int64
			texts   []string
			hasHire bool
		)
		for _, field := range readProtoFields(entry.bytes) {
			switch field.number {
			case 2:
				if field.bytes != nil {
					texts = append(texts, collectProtoTexts(field.bytes)...)
				}
			case 3:
				if field.bytes == nil {
					rawTS = int64(field.varint)
				}
			case 5:
				if field.bytes != nil {
					nick = strings.TrimSpace(string(field.bytes))
				}
			case 6:
				if field.bytes == nil {
					scene = int64(field.varint)
				}
			}
		}
		for _, text := range texts {
			if strings.Contains(text, "雇佣了") {
				hasHire = true
				break
			}
		}
		if !hasHire {
			continue
		}
		if nick == "" {
			for _, text := range texts {
				t := strings.TrimSpace(text)
				if t == "" || strings.Contains(t, "雇佣") || strings.Contains(t, "看看") || strings.Contains(t, "快去看看") {
					continue
				}
				if n := utf8.RuneCountInString(t); n >= 1 && n <= 24 {
					nick = t
					break
				}
			}
		}
		at := rawTS
		 
		if at > 0 && at < 100_000_000_000 {
			at *= 1000
		}
		notices = append(notices, HiredNotice{Employer: nick, AtMillis: at, Scene: scene})
	}
	return notices
}

 
func collectProtoTexts(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, 4)
	var walk func([]byte, int)
	walk = func(data []byte, depth int) {
		if len(data) == 0 || depth > 6 {
			return
		}
		nested := false
		for _, field := range readProtoFields(data) {
			if field.bytes != nil {
				child := field.bytes
				if looksUtf8Text(child) {
					out = append(out, strings.TrimSpace(string(child)))
				} else if len(child) > 0 {
					nested = true
					walk(child, depth+1)
				}
			}
		}
		if !nested && looksUtf8Text(data) {
			out = append(out, strings.TrimSpace(string(data)))
		}
	}
	walk(raw, 0)
	return out
}

 
func looksUtf8Text(data []byte) bool {
	if len(data) < 2 || !utf8.Valid(data) {
		return false
	}
	printable := 0
	for _, r := range string(data) {
		if r == '\n' || r == '\t' || r == '\r' || (r >= 0x20 && r != 0x7f) {
			printable++
			continue
		}
		return false
	}
	return printable >= 2
}

 
func NoticeFramePayload(notices []HiredNotice) json.RawMessage {
	encoded, _ := json.Marshal(notices)
	return encoded
}
