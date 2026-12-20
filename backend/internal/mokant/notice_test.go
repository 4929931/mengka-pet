package mokant

import (
	"testing"
)

func testPBVarint(buf []byte, v uint64) []byte {
	for v >= 0x80 {
		buf = append(buf, byte(v)|0x80)
		v >>= 7
	}
	return append(buf, byte(v))
}

func testPBBytes(buf []byte, field int, data []byte) []byte {
	buf = testPBVarint(buf, uint64(field)<<3|2)
	buf = testPBVarint(buf, uint64(len(data)))
	return append(buf, data...)
}

func testPBInt(buf []byte, field int, v uint64) []byte {
	buf = testPBVarint(buf, uint64(field)<<3)
	return testPBVarint(buf, v)
}

func TestParseHiredNotices(t *testing.T) {
	 
	 
	hire := []byte{}
	hire = testPBBytes(hire, 1, []byte("123456"))
	for _, text := range []string{"01:45 雇佣了", "小明", "，快去看看TA吧！"} {
		hire = testPBBytes(hire, 2, []byte(text))
	}
	hire = testPBInt(hire, 3, 1766000000000)
	hire = testPBBytes(hire, 5, []byte("小明"))
	hire = testPBInt(hire, 6, 6400)

	other := []byte{}
	other = testPBBytes(other, 1, []byte("789"))
	other = testPBBytes(other, 2, []byte("点赞了你的宠物"))
	other = testPBInt(other, 3, 1766000005000)

	body := append(testPBBytes(nil, 1, hire), testPBBytes(nil, 1, other)...)
	notices := ParseHiredNotices(body)
	if len(notices) != 1 {
		t.Fatalf("notices=%d want 1: %+v", len(notices), notices)
	}
	n := notices[0]
	if n.Employer != "小明" || n.AtMillis != 1766000000000 || n.Scene != 6400 {
		t.Fatalf("unexpected notice: %+v", n)
	}
}

func TestParseHiredNoticesNickFallbackAndSeconds(t *testing.T) {
	hire := []byte{}
	for _, text := range []string{"02:00 雇佣了", "小花", "，快去看看TA吧！"} {
		hire = testPBBytes(hire, 2, []byte(text))
	}
	hire = testPBInt(hire, 3, 1766000000)  
	body := testPBBytes(nil, 1, hire)
	notices := ParseHiredNotices(body)
	if len(notices) != 1 || notices[0].Employer != "小花" || notices[0].AtMillis != 1766000000000 {
		t.Fatalf("unexpected notices: %+v", notices)
	}
}
