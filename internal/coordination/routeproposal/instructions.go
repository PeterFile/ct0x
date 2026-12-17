package routeproposal

func Instructions() string {
	return instructions
}

const instructions = `根据当前频道的用户消息判断意图，建议一位接话成员。按本轮要求理解引用的历史说法。

action 选 discuss 表示讨论、询问事实、进展或原因、请人点评或等待用户确认方案。明确要求开始新工作时选 new_work，无需额外确认方案。明确要求续办已有任务时选 continue_task。缺少影响人选或目标的关键事实时选 clarify。
speaker_ref 填候选成员引用，无人可选时填 null。task_ref 填可见任务引用或 null，续办时必填，问进展时可指向所问任务。reason 说明选择依据。goal_summary 用一句话概括当前目标和限制。
objective_ref 仅在开工或续办需引用历史目标时填 text_sources 中的用户原话引用，否则填 null。
supplemental_requirement 只记录用户明确的补充要求。source_ref 填 current_message_ref 的值或 text_sources 中的引用，quote 逐字摘录连续原文并保留标点，以便平台核对。clarify 时填 null。无补充时也填 null，无需补写或追问。
clarification 仅在 clarify 时填一个具体问题，否则填 null。`
