package coordination

import (
	"regexp"
	"strings"
)

const directoryDenialMarker = `(?:暂?不(?:要|用|得|许|能|允许|准|可)|暂?不|无需|禁止|严禁|别|切?勿)`

var (
	directoryDenialSignal = regexp.MustCompile(directoryDenialMarker)
	pastLimitIntroduction = regexp.MustCompile(`^(?:` + previousTime + `|历史) *的? *(?:` + restrictionKind + `|例子|示例|记录)`)
	pastLimitTime         = regexp.MustCompile(`^(?:` + earlierTime + `|过去|曾经) *`)
	currentLimitTime      = regexp.MustCompile(currentWork)
	discussedLimit        = regexp.MustCompile(`^(?:` + writeRequester + `)*(?:引用|摘录|转述|复述|讨论|解释|举例)`)
	questionedLimit       = regexp.MustCompile(`(?:^(?:请问 *)?|(?:核对|确认|查明|分析|说明|请问|判断|查看|考虑) *)(?:为什么|为何|是否|能否)`)
	liftedLimit           = regexp.MustCompile(`(?:` + directoryDenialMarker + `|不是|并非|还?没(?:有)?|尚?未|不再|不必|解除|撤销|取消) *$`)
	mentionedLimitEnd     = regexp.MustCompile(`^(?:[以之]?[前后]|时|这句话|这条(?:规定|要求)|的 *(?:原因|理由|口径|记录|例子|示例|说明|讨论|历史))`)
	descriptiveLimitEnd   = regexp.MustCompile(`^(?:也|仍|照样|同样) *(?:能|可|会)`)
)

type directoryDenial struct {
	actionAndTarget *regexp.Regexp
	target          *regexp.Regexp
	actionOnly      *regexp.Regexp
}

func (denial directoryDenial) matches(clause string) bool {
	if strings.ContainsAny(clause, "()（）") || parentheticalExample.MatchString(clause) ||
		pastLimitIntroduction.MatchString(clause) || discussedLimit.MatchString(clause) {
		return false
	}
	for _, span := range directoryDenialSignal.FindAllStringIndex(clause, -1) {
		before := strings.TrimSpace(clause[:span[0]])
		if liftedLimit.MatchString(before) || questionedLimit.MatchString(before) {
			continue
		}
		if past := pastLimitTime.FindStringIndex(before); past != nil {
			context := before[past[1]:]
			if !currentLimitTime.MatchString(context) && !denial.target.MatchString(context) {
				continue
			}
		}
		after := strings.TrimSpace(clause[span[1]:])
		if match := denial.actionAndTarget.FindStringIndex(after); match != nil {
			suffix := strings.TrimSpace(after[match[1]:])
			descriptive := clause[span[0]:span[1]] == "不" && descriptiveLimitEnd.MatchString(suffix)
			if !descriptive && !attributeComplement.MatchString(suffix) && !mentionedLimitEnd.MatchString(suffix) {
				return true
			}
		}
		if denial.actionOnly.MatchString(after) {
			if target := denial.target.FindStringIndex(before); target != nil &&
				!strings.HasPrefix(strings.TrimSpace(before[target[1]:]), "的") {
				return true
			}
		}
	}
	return false
}

func historicalDirectoryLimit(clause, next string) bool {
	return pastRestriction.MatchString(clause) || pastApproval.MatchString(conditionalHead(next))
}
