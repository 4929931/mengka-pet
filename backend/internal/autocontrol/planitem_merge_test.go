package autocontrol

import "testing"

func i64p(v int64) *int64 { return &v }

func baseSchoolItem() PlanItem {
	return PlanItem{
		ID:              "926cc9d2",
		Activity:        "school",
		ControlMode:     "count",
		Count:           32,
		LearningTarget:  "智力",
		ExecutedCount:   4,
		ExecutedSeconds: 10800,
		Completed:       false,
	}
}

// 仅下调次数（仍大于已执行）：保留进度，不完成。
func TestMergePlanItem_CountReducedKeepsProgress(t *testing.T) {
	previous := baseSchoolItem()
	incoming := baseSchoolItem()
	incoming.Count = 20
	incoming.ExecutedCount = 0
	incoming.ExecutedSeconds = 0
	incoming.Completed = false

	if planItemDefinitionEqual(previous, incoming) {
		t.Fatal("改次数后定义不应相等")
	}
	if !planItemStructureEqual(previous, incoming) {
		t.Fatal("仅改次数结构应相等")
	}

	mergePlanItem(previous, &incoming)
	if incoming.ExecutedCount != 4 {
		t.Fatalf("已执行次数应保留为4，实际=%d", incoming.ExecutedCount)
	}
	if incoming.ExecutedSeconds != 10800 {
		t.Fatalf("已执行秒数应保留为10800，实际=%d", incoming.ExecutedSeconds)
	}
	if incoming.Completed {
		t.Fatal("新目标20>已执行4，不应标记完成")
	}
}

// 下调到已执行次数以内：保留进度并直接判定完成。
func TestMergePlanItem_CountBelowExecutedCompletes(t *testing.T) {
	previous := baseSchoolItem()
	incoming := baseSchoolItem()
	incoming.Count = 3
	incoming.ExecutedCount = 0
	incoming.Completed = false

	mergePlanItem(previous, &incoming)
	if incoming.ExecutedCount != 4 {
		t.Fatalf("已执行次数应保留为4，实际=%d", incoming.ExecutedCount)
	}
	if !incoming.Completed {
		t.Fatal("已执行4>=新目标3，应标记完成")
	}
}

// 定义完全一致：原样保留。
func TestMergePlanItem_IdenticalPreserves(t *testing.T) {
	previous := baseSchoolItem()
	previous.Completed = true
	incoming := baseSchoolItem()
	incoming.ExecutedCount = 0
	incoming.ExecutedSeconds = 0
	incoming.Completed = false

	mergePlanItem(previous, &incoming)
	if incoming.ExecutedCount != 4 || incoming.ExecutedSeconds != 10800 {
		t.Fatal("完全一致时应保留全部进度")
	}
	if !incoming.Completed {
		t.Fatal("完全一致时应保留原完成标志")
	}
}

// 结构性变更（学习目标变化）：清零。
func TestMergePlanItem_StructuralChangeResets(t *testing.T) {
	previous := baseSchoolItem()
	incoming := baseSchoolItem()
	incoming.LearningTarget = "魅力"
	incoming.ExecutedCount = 0
	incoming.Completed = false

	if planItemStructureEqual(previous, incoming) {
		t.Fatal("学习目标变了，结构不应相等")
	}
	mergePlanItem(previous, &incoming)
	if incoming.ExecutedCount != 0 || incoming.ExecutedSeconds != 0 {
		t.Fatal("结构变更应清零进度")
	}
	if incoming.Completed {
		t.Fatal("结构变更后不应完成")
	}
}

// 时长模式，仅改小时：保留秒数并按新目标重判。
func TestMergePlanItem_DurationHoursChanged(t *testing.T) {
	previous := PlanItem{
		ID: "x", Activity: "school", ControlMode: "duration",
		Hours: 6, ExecutedSeconds: 3 * 3600,
	}
	// 新目标 4 小时，已学 3 小时：未完成。
	incoming := PlanItem{
		ID: "x", Activity: "school", ControlMode: "duration", Hours: 4,
	}
	mergePlanItem(previous, &incoming)
	if incoming.ExecutedSeconds != 3*3600 {
		t.Fatalf("已执行秒数应保留，实际=%d", incoming.ExecutedSeconds)
	}
	if incoming.Completed {
		t.Fatal("已学3h<新目标4h，不应完成")
	}

	// 新目标 2 小时：已学 3h 超过，应完成。
	incoming2 := PlanItem{
		ID: "x", Activity: "school", ControlMode: "duration", Hours: 2,
	}
	mergePlanItem(previous, &incoming2)
	if !incoming2.Completed {
		t.Fatal("已学3h>=新目标2h，应标记完成")
	}
}

// 打工项含指针字段，仅改次数：结构相等、保留进度。
func TestMergePlanItem_WorkCountOnlyChange(t *testing.T) {
	previous := PlanItem{
		ID: "w", Activity: "work", ControlMode: "count", Count: 10,
		WorkCareerType: i64p(2), WorkOption: "街巷跑腿", WorkSubEventType: i64p(7),
		ExecutedCount: 2,
	}
	incoming := PlanItem{
		ID: "w", Activity: "work", ControlMode: "count", Count: 5,
		WorkCareerType: i64p(2), WorkOption: "街巷跑腿", WorkSubEventType: i64p(7),
	}
	if !planItemStructureEqual(previous, incoming) {
		t.Fatal("打工项仅改次数，结构应相等")
	}
	mergePlanItem(previous, &incoming)
	if incoming.ExecutedCount != 2 {
		t.Fatalf("打工已执行次数应保留，实际=%d", incoming.ExecutedCount)
	}

	// 换了打工子事件：结构变更，清零。
	incoming2 := incoming
	incoming2.Count = 5
	incoming2.WorkSubEventType = i64p(8)
	if planItemStructureEqual(previous, incoming2) {
		t.Fatal("打工子事件变了，结构不应相等")
	}
	mergePlanItem(previous, &incoming2)
	if incoming2.ExecutedCount != 0 {
		t.Fatal("打工子事件变更应清零")
	}
}
