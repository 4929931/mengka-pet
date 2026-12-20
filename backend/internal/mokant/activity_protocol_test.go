package mokant
import "testing"
func pbVarint(t *testing.T, value uint64) []byte {
	t.Helper()
	out := make([]byte, 0, 10)
	for {
		b := byte(value & 0x7f)
		value >>= 7
		if value > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if value == 0 {
			return out
		}
	}
}

func pbTag(t *testing.T, number, wire int) []byte {
	t.Helper()
	return pbVarint(t, uint64(number)<<3|uint64(wire))
}

func pbBytes(t *testing.T, number int, payload []byte) []byte {
	t.Helper()
	out := pbTag(t, number, 2)
	out = append(out, pbVarint(t, uint64(len(payload)))...)
	return append(out, payload...)
}

func pbNum(t *testing.T, number int, value uint64) []byte {
	t.Helper()
	out := pbTag(t, number, 0)
	return append(out, pbVarint(t, value)...)
}

func pbText(t *testing.T, number int, value string) []byte {
	t.Helper()
	return pbBytes(t, number, []byte(value))
}

 
 
