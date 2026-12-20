package autocontrol

import (
	"encoding/binary"
	"encoding/hex"
)

func touchTestCoinsHex(coins int64) string {
	gold := binary.AppendUvarint([]byte{8}, uint64(coins))
	wrap := func(tag byte, b []byte) []byte { return append(append([]byte{tag}, byte(len(b))), b...) }
	entry := append([]byte{8, 5}, wrap(0x12, gold)...)
	return hex.EncodeToString(wrap(0x22, wrap(0x0a, entry)))
}
