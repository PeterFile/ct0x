package routeproposal

import (
	"errors"
	"strings"
	"testing"
)

func TestInvestigationProposalBindsConditionAndReport(t *testing.T) {
	req, err := BuildInvestigation("请记录看到的现象。", "最新导出文件没有数据行。", []string{"重复请求", "导出只有表头"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		raw  string
		want int
		err  error
	}{
		{"current with original evidence", `{"stance":"current_report","condition_ref":"I2","evidence":"最新导出文件没有数据行。"}`, 1, nil},
		{"quoted waiver", `{"stance":"quoted","condition_ref":null,"evidence":null}`, -1, nil},
		{"negation waiver", `{"stance":"negated","condition_ref":null,"evidence":null}`, -1, nil},
		{"historical waiver", `{"stance":"historical","condition_ref":null,"evidence":null}`, -1, nil},
		{"question waiver", `{"stance":"question","condition_ref":null,"evidence":null}`, -1, nil},
		{"noncurrent with authority", `{"stance":"quoted","condition_ref":"I2","evidence":"最新导出文件没有数据行。"}`, -1, ErrInvalidProposal},
		{"unknown condition", `{"stance":"current_report","condition_ref":"I3","evidence":"最新导出文件没有数据行。"}`, -1, ErrInvalidProposal},
		{"evidence copied from user trigger", `{"stance":"current_report","condition_ref":"I2","evidence":"请记录看到的现象。"}`, -1, ErrInvalidProposal},
		{"model sets operation", `{"stance":"current_report","condition_ref":"I2","evidence":"最新导出文件没有数据行。","operation":"workspace_write"}`, -1, ErrInvalidProposal},
		{"duplicate stance", `{"stance":"quoted","stance":"current_report","condition_ref":"I2","evidence":"最新导出文件没有数据行。"}`, -1, ErrInvalidProposal},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := req.Decode(strings.NewReader(tc.raw))
			if !errors.Is(err, tc.err) || (got == nil) != (tc.want < 0) {
				t.Fatalf("Decode = (%+v, %v), want condition %d and error %v", got, err, tc.want, tc.err)
			}
			if got != nil && (got.Condition != tc.want || got.EvidenceStart != 0 || got.EvidenceEnd != len(req.report)) {
				t.Fatalf("Decode returned unexpected source binding %+v", got)
			}
		})
	}
	if req.Binds(InvestigationProposal{Condition: 1, EvidenceStart: 1, EvidenceEnd: len(req.report)}) {
		t.Fatal("accepted an evidence offset inside a UTF-8 character")
	}
}
