package platform

import (
	"strings"
	"testing"
	"time"

	"agentworkspace/internal/domain"
)

func TestExecutorSwitchConfirmedProgress(t *testing.T) {
	tick := time.Now()
	turn := domain.Turn{
		ID: "source", ClaimToken: "internal-claim", State: domain.RunSucceeded, AcceptedNativeID: "private-native",
		Receipt: &domain.ExecutionReceipt{
			State: domain.RunSucceeded, Text: "日期已核对，待核对金额。password=fixture-private",
			Tools: []domain.LiveToolActivity{
				{LiveToolDetails: domain.LiveToolDetails{Detail: "旧步骤"}},
				{LiveToolDetails: domain.LiveToolDetails{Detail: "请核对列数", Name: "internal-claim", Error: "private-native", Summary: "https://example.invalid/private"}},
			},
		},
	}
	progress := executorProgress(turn, 1)
	if !strings.HasPrefix(progress.Result, "日期已核对") || strings.Contains(progress.Result, "fixture-private") || !progress.Cropped || len(progress.Tools) != 1 {
		t.Fatal("文字或工具交接缺少进度，或未按范围截取")
	}
	tool := progress.Tools[0]
	if tool.Detail != "请核对列数" || tool.Name != "" || tool.Error != "" || tool.Summary != "" {
		t.Fatal("工具交接泄露了内部标识或受保护地址")
	}
	turn.CancelRequestedAt = &tick
	if got := executorProgress(turn, 0); got.Result != "" || len(got.Tools) != 0 || !got.Cropped {
		t.Fatal("原执行的迟到回复进入了新执行")
	}
}
