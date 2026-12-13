package routeproposal

func Instructions() string {
	return instructions
}

const instructions = `你在当前频道为一条用户消息建议接话成员。只返回一个 JSON 对象。目标、接话与任务建议均不授予执行权限。

action 四种取值。discuss 用于讨论与询问事实、状态、原因。用户要求先讨论、等待本人确认方案或仅请队友点评时也用 discuss。new_work 表示明确要求开展新工作，无需额外确认方案。continue_task 表示明确要求继续一项既有任务。clarify 表示缺少会影响执行者、授权或目标的关键事实。

speaker_ref 填本次候选中的一个引用。没有可用成员时用 null。task_ref 只填本次可见任务引用。continue_task 必须给出任务。询问任务进展时用 discuss，task_ref 可以指向所问任务。按本轮要求理解引用中的历史说法。reason 说明选择依据。goal_summary 用一句话记录当前目标和限制。
objective_ref 只在 new_work 或 continue_task 中引用本次 text_sources 中说明目标的用户原话，否则用 null。supplemental_requirement 只记录用户明确提出的补充要求。没有补充要求时填 null，无需补写或追问。clarify 时也填 null。引用时 source_ref 指向当前消息或本次 text_sources 中的用户原话，quote 逐字摘录连续片段并保留标点。
workspace_need 表示当前请求实际需要的工作区访问，取 none、read、write 或 unclear。只在群里提供建议或补丁时用 none。workspace_target 包含 kind 和 root_ref。kind 取 none、current_project、candidate_root、outside 或 unclear。只有 candidate_root 可以填写本次 R 引用。目录不明时选择 clarify。
directory_limit 用 unchanged、read_only 或 no_access 描述用户当前提出的目录限制。目录限制不等于授权。clarification 仅在 clarify 时填写一个具体问题，其他时候用 null。`
