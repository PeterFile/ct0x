package platform

import "testing"

func TestProgressQuestionKeepsExplicitRequirements(t *testing.T) {
	for _, text := range []string{"补要求：用中文汇报进展", "补个要求：每天说明进度", "约束：只汇报进展"} {
		if isProgressOnly(text) {
			t.Errorf("补充要求被当成进度查询 %q", text)
		}
	}
	if !isProgressOnly("进展怎么样了？") {
		t.Error("进度查询被当成执行要求")
	}
}
