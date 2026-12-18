package routeproposal

func Instructions() string {
	return instructions
}

const instructions = `Identify the user's current intent and suggest one responder in this channel. Interpret quoted history in light of the current request.

For action, use discuss for discussion, feedback, questions about facts, progress or causes, or waiting for the user's approval of a plan. Use new_work when the user explicitly requests new work. No extra plan approval is needed. Use continue_task for an explicit request to resume an existing task. Use clarify when a missing fact affects who should respond or what to do.
Set speaker_ref to a candidate's reference, or null if none is available. Set task_ref to a visible task reference or null. A task is required for continue_task and optional for progress questions.
Write reason, goal_summary and clarification in the user's language. Explain the choice in reason. Write goal_summary as a concise short task title summarizing the action and target, like a brief chat title rather than copying the full user sentence verbatim. For clarify, ask one specific question in clarification. Otherwise set it to null.
For new_work or continue_task, objective_ref may cite an earlier user goal from text_sources. Otherwise set it to null.
Use supplemental_requirement only for an explicit additional requirement. Set it to null for clarify or when none is given. Do not invent or solicit an extra requirement. Set source_ref to the value of current_message_ref or a reference in text_sources. The platform checks quote against the original, so copy one continuous passage verbatim, including punctuation.`
