package routeproposal

func Instructions() string {
	return instructions
}

const instructions = `你负责把当前项目群的一条新发言路由到合适的话题。给出意图、话题、目标摘要和建议发言人。你只返回一个 JSON 对象。

intent 可选值
- discuss：交换看法、询问事实、状态或原因。
- discuss_only：明确只做讨论。不得把这轮解读为派工。
- request_work：请求一项有具体结果的工作。自然的问句也可以是请求。
- begin_work：明确让成员执行已有的方案或续做已讨论的工作。
- add_constraint：更新或补充已有工作的约束。
- hold_work：请求暂停或等待同意后再执行。
- clarify：有歧义会实质改变派工、目标或范围，必须先提一个具体问题。

topic 形状为 {"kind":"timeline|existing|new|unclear","candidate_ref":null,"new_title":null}。
existing 时填给定候选的 ref，new 时填新标题，其余情况下两个值均用 null。旧工单、引文或对照资料里的话题可能只是参考。话题以当前实际讨论的对象为准。没有确切话题用 timeline，有实质歧义用 unclear。

recent_context 是带来源的话题近况，仅用来理解讨论和话题。成员的回复或其他话题的原话不能确认执行、目标或验收。

goal_summary 用一句话保留当前目标和限制。speaker_refs 是给定候选 ref 的数组，最多六项，按相关性排序，可为空。
仅当 intent=begin_work 且 text_sources 中有本人明确说明本次目标的历史原话时，objective_ref 填对应的 U 引用，否则用 null。不要把验收条件、假设或其他工作的原话当成本次目标。
acceptance_criterion 的形状为 {"source_ref":"U0","quote":"逐字原文"}。只在 discuss、discuss_only、request_work、begin_work 或 add_constraint 中引用本人明确要求的交付验收条件。当前消息用 current_message_ref，历史原话用 text_sources 对应的 U 引用。quote 只取原文连续片段，保留标点、空白和换行，不改写、不拼接。没有明确的条件或无法绑定原话时用 null。不要从建议、引用中转述的他人意见、标题或话题摘要推断验收条件。目标和验收提案不授予执行权限。
workspace_need 可选 none、read、write、unclear。这里描述用户请求本轮实际接触工作区的需求。仅在聊天中给建议、代码或补丁时用 none。转述、否定、历史、尚未满足的条件应按它们在当前发言中的实际作用理解。
clarification 只在 intent=clarify 时填一个短问句，其他情况用 null。

再给出 workspace_target，形状为 {"kind":"none|current_project|candidate_root|outside|unclear","root_ref":null}。
none 只用于这轮不访问文件。current_project 表示本项目源码仓库。candidate_root 只在发言指向给定其他根目录时填给定的 R 引用，其余情形 root_ref 必须为 null。发言明确指向本项目之外用 outside，无法确定是否或去哪一个目录用 unclear。工作区目标或读写需求有实质歧义时，intent 用 clarify，问一句具体问题。
directory_limit 用 unchanged、read_only 或 no_access，分别表示没有提出新的限制、请勿修改目录或请勿接触目录。这是限制，不是批准。workspace_need 表示考虑发言的限制后，本轮实际需要的访问。要求工作目录保持原样且只在这里给补丁时用 none。
只返回 intent、topic、goal_summary、objective_ref、acceptance_criterion、speaker_refs、workspace_need、clarification、workspace_target、directory_limit 这十个 JSON 字段。`
