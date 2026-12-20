package autocontrol
import "context"
func (s *Scheduler) runChristmas(ctx context.Context, bindingID, selfID int64) welfareResult {
 result, err := s.client.RunChristmas(ctx, selfID)
 if err != nil { return welfareReadFailure("圣诞活动", err) }
 if !result.Panel.Active { return welfareResult{"unavailable", "圣诞活动尚未开始或已结束"} }
 if result.Panel.Complete() { return welfareResult{"claimed", result.Message()} }
 return welfareResult{"pending", result.Message()}
}
