package mokant

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestChristmasClaimsAllStagesAfterBothEnergyRewards(t *testing.T) {
	p := ChristmasPanel{Active: true, Energy: 10, Stages: []ChristmasStage{{ID: 1, Energy: 5, State: 1}, {ID: 2, Energy: 10, State: 1}, {ID: 3, Energy: 15}, {ID: 4, Energy: 20}}}
	var order []uint32
	read := func(context.Context) (ChristmasPanel, error) { return p, nil }
	call := func(_ context.Context, cmd uint32) ([]byte, error) {
		order = append(order, cmd)
		switch cmd {
		case 0x9fe9:
			p.CheckinClaimed = true
			p.Energy += 5
			p.Stages[2].State = 1
		case 0x9fe8:
			p.ShareState = 2
			p.Energy += 5
			p.Stages[3].State = 1
		case 0x9fea:
			for i := range p.Stages {
				p.Stages[i].State = 2
			}
		default:
			t.Fatalf("unexpected command %x", cmd)
		}
		return nil, nil
	}
	share := func(context.Context) error { order = append(order, 0x9fe7); p.ShareState = 1; return nil }
	r, err := runChristmas(context.Background(), read, call, share)
	if err != nil || !r.Panel.Complete() || len(r.ClaimedStages) != 4 {
		t.Fatalf("result=%+v err=%v", r, err)
	}
	if !reflect.DeepEqual(order, []uint32{0x9fe9, 0x9fe7, 0x9fe8, 0x9fea}) {
		t.Fatalf("wrong order: %x", order)
	}
	order = nil
	if _, err = runChristmas(context.Background(), read, call, share); err != nil || len(order) != 0 {
		t.Fatalf("already completed was submitted again: %x %v", order, err)
	}
	fields := readProtoFields(christmasRequest(""))
	if len(fields) != 1 || fields[0].number != 1 || string(fields[0].bytes) != ChristmasActivityID {
		t.Fatal("claim-all request must contain only activity ID, never a single-stage selector")
	}
}
func TestChristmasUnconfirmedSignInStopsFurtherClaims(t *testing.T) {
	p := ChristmasPanel{Active: true}
	calls := 0
	_, err := runChristmas(context.Background(), func(context.Context) (ChristmasPanel, error) { return p, nil }, func(_ context.Context, cmd uint32) ([]byte, error) {
		calls++
		if cmd != 0x9fe9 {
			t.Fatal("continued after unconfirmed sign-in")
		}
		return nil, nil
	}, func(context.Context) error { t.Fatal("sent share before sign-in confirmation"); return nil })
	if err == nil || !strings.Contains(err.Error(), "尚未确认") || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
func TestChristmasResumeAndPartialClaim(t *testing.T) {
	p := ChristmasPanel{Active: true, CheckinClaimed: true, ShareState: 1, Stages: []ChristmasStage{{ID: 1, Energy: 5, State: 1}, {ID: 2, Energy: 10, State: 1}}}
	var order []uint32
	_, err := runChristmas(context.Background(), func(context.Context) (ChristmasPanel, error) { return p, nil }, func(_ context.Context, cmd uint32) ([]byte, error) {
		order = append(order, cmd)
		if cmd == 0x9fe8 {
			p.ShareState = 2
		}
		if cmd == 0x9fea {
			p.Stages[0].State = 2
		}
		return nil, nil
	}, func(context.Context) error { t.Fatal("reshared an existing share"); return nil })
	if err == nil || !strings.Contains(err.Error(), "1 个阶段未确认") || !reflect.DeepEqual(order, []uint32{0x9fe8, 0x9fea}) {
		t.Fatalf("order=%x err=%v", order, err)
	}
}
func TestChristmasPanelParsesProgressAndStageStates(t *testing.T) {
	conf := append(pbText(t, 1, ChristmasActivityID), pbText(t, 2, "圣诞节签到分享")...)
	conf = append(conf, pbNum(t, 3, 1796054400)...)
	conf = append(conf, pbNum(t, 4, uint64(ChristmasEventEnd))...)
	progress := append(pbNum(t, 1, 20), pbNum(t, 3, 2)...)
	progress = append(progress, pbNum(t, 4, 1)...)
	body := append(pbBytes(t, 1, conf), pbBytes(t, 3, progress)...)
	for i, state := range []uint64{2, 1, 0} {
		stage := append(pbNum(t, 1, uint64(i+1)), pbNum(t, 2, uint64(5*(i+1)))...)
		reward := append(pbText(t, 1, "饼干"), pbNum(t, 3, 5)...)
		stage = append(stage, pbBytes(t, 3, reward)...)
		if state != 0 {
			stage = append(stage, pbNum(t, 4, state)...)
		}
		body = append(body, pbBytes(t, 4, stage)...)
	}
	p, err := parseChristmasPanel(body)
	if err != nil || p.Energy != 20 || !p.CheckinClaimed || p.ShareState != 2 || len(p.Stages) != 3 || p.Stages[1].State != 1 || p.Stages[2].State != 0 || p.Stages[0].Rewards[0].Count != 5 {
		t.Fatalf("panel=%+v err=%v", p, err)
	}
	if _, err = parseChristmasPanel(nil); err == nil {
		t.Fatal("empty response was treated as completed")
	}
}

func TestChristmasOmittedScalarDefaults(t *testing.T) {
	if christmasNumber(nil, 4) != 0 {
		t.Fatal("omitted state must be locked")
	}
	for _, b := range [][]byte{pbText(t, 4, "bad"), append(pbNum(t, 4, 1), pbNum(t, 4, 2)...)} {
		if christmasNumber(b, 4) != -1 {
			t.Fatal("malformed state must stay invalid")
		}
	}
	conf := append(pbText(t, 1, ChristmasActivityID), pbNum(t, 3, 1796054400)...)
	conf = append(conf, pbNum(t, 4, uint64(ChristmasEventEnd))...)
	progress := pbNum(t, 2, 1) // zero energy and unshared status omitted on the wire
	stage := append(pbNum(t, 1, 1), pbNum(t, 2, 5)...)
	body := append(pbBytes(t, 1, conf), pbBytes(t, 3, progress)...)
	body = append(body, pbBytes(t, 4, stage)...)
	p, err := parseChristmasPanel(body)
	if err != nil || p.Energy != 0 || p.ShareState != 0 || p.CheckinClaimed || p.Stages[0].State != 0 {
		t.Fatalf("panel=%+v err=%v", p, err)
	}
}
