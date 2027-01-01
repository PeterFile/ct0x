import { t } from "../../i18n/workspace";
import { getAnswerPath, isTerminalWrite, type Write } from "../../api/client";
import { confirmedAnswer, inQuestionChat, sameAnswerSource, sameDirectOrigin, validDirectAnswer } from "../../api/answers";
import { branchesPath, directPath, validDirectWrite } from "../../api/directChats";
import { isPublicationAction, publicationActions } from "../../api/publication";
import { validSyncRequest } from "../../api/worktrees";
import type { AnswerInput, BranchInput, Channel, Decision, DirectChat, InboxChannel, Member, Project, Task } from "../../api/types";
import { answerSummary } from "../inbox/answerSummary";
import { canRetryAnswer } from "../inbox/OriginalAnswer";

export type JournalContext = {
  projects?: Project[];
  channels?: Channel[];
  directChats?: DirectChat[];
  decisions?: Decision[];
  tasks?: Task[];
  members?: Member[];
  inbox?: InboxChannel[];
};

const actions = { POST: "发起请求", PATCH: "修改", PUT: "保存", DELETE: "删除" } as const;
export const directReconcileWarning = "之前的操作可能已生效。系统核实进程已退出后，才会将本轮标记为失败，不会重发原消息。排队的消息可能继续执行，未确认的费用仍需核对。";
export const projectChatWarning = "关联的私聊将保留为只读历史，不能再发送消息，也不再使用项目记忆和文件。附件仅显示名称，不能预览或下载。";
type WorkspaceMessage = Parameters<typeof t>[0];
const resources: Record<string, WorkspaceMessage> = {
  "quick-channels": "新建会话", pin: "会话置顶", "primary-chat": "Bot 主会话",
  quotas: "额度", routing: "成员自动切换", bots: "Bot", "direct-chats": "私聊",
  read: "标为已读", projects: "项目", channels: "频道", members: "成员", "agent-profiles": "预设模板",
  messages: "消息", answer: "待决答复", tasks: "任务", subareas: "子区", cancel: "取消请求", skills: "技能",
  repositories: "项目仓库", schedules: "定时工作", "schedule-failures": "定时工作死信",
  publication: "GitHub 发布",
  "project-experiences": "项目经验", reconcile: "执行对账", compact: "会话压缩", "apply-worktree": "合回工作树",
  discard: "丢弃工作树", "work-inputs": "工作输入", reroute: "重新安排消息", sync: "同步消息", "dead-letters": "死信",
  delegations: "委派", handbacks: "交回工作", pause: "暂停任务", resume: "继续任务", attempts: "执行",
  dependencies: "任务依赖", restore: "恢复任务",
  share: "分享经验", retire: "停用经验", providers: "服务商", reprobe: "重新检测", configuration: "连接配置", selection: "程序选择",
  "release-worktree": "释放工作树", accounts: "服务商账号", "recover-compaction": "替代会话",
  "executor-switch": "切换 Agent 和模型",
  "look-around": "只读巡检", suggestions: "主动建议",
};

function decode(value?: string) {
  if (value) {
    try { return decodeURIComponent(value); } catch { return value; }
  }
}

export function writeDetails(write: Write, context: JournalContext, history?: Decision[]) {
  const segments = write.path.split("?")[0].split("/").slice(3);
  const last = segments.at(-1);
  const kind = segments[0] === "skill-imports" || segments[0] === "skill-drafts" ? "skills" : [...segments].reverse().find(key => Object.hasOwn(resources, key));
  const stopTask = last === "cancel" && segments[4] === "tasks" && segments.length === 7;
  const sync = last === "sync" && segments[4] === "worktree";
  const resource = isTerminalWrite(write) ? t("终端") : stopTask ? t("停止任务") : sync ? t("同步工作树") : kind ? t(resources[kind]) : t("工作台写入");
  const input = write.body && typeof write.body === "object" ? write.body as Record<string, unknown> : {};
  const field = (name: string) => typeof input[name] === "string" ? input[name] : "";
  const answer = input as unknown as AnswerInput;
  const found = last === "answer" ? (history ?? context.decisions)?.find(item => item?.id && getAnswerPath(item.id) === write.path) : undefined;
  const source = last === "answer" ? answer.direct_source : undefined;
  const decision = found && sameAnswerSource(found, answer) && (!write.answerOrigin || sameDirectOrigin(found, write.answerOrigin)) ? found : undefined;
  const same = decision?.version === answer.version ? decision : undefined;
  const localWatch = segments[0] === "skills" && last === "local-watch" && write.method === "PUT";
  const skill = localWatch || ((segments[0] === "skills" || segments[0] === "skill-imports") && write.method === "POST");
  const direct = segments[0] === "direct-chats";
  const branch = write.path === branchesPath && validDirectWrite(write) ? write.body as BranchInput : undefined;
  const pin = kind === "pin";
  const chatId = pin ? field("direct_chat_id") : branch ? branch.source.direct_chat_id : direct ? segments[1] : source?.direct_chat_id;
  const chat = chatId ? context.directChats?.find(item => item.id === chatId) : undefined;
  const projectId = branch ? branch.source.project_id || write.branchProject :
    direct || source || pin ? chat?.project_id || field("project_id") : segments[0] === "projects" ? decode(segments[1]) : skill ? field("project_id") :
    write.inspectionTarget?.project_id || decision?.project_id || answer.chat_source?.project_id;
  const channelId = branch ? branch.source.channel_id : segments[2] === "channels" ? decode(segments[3]) : kind === "retire" ? write.experienceChannel :
    kind === "share" || kind === "project-experiences" || skill || pin ? field("channel_id") :
    write.inspectionTarget?.channel_id || decision?.channel_id || answer.chat_source?.channel_id;
  const project = context.projects?.find(item => item.id === projectId);
  const channel = context.channels?.find(item => item.project_id === projectId && item.id === channelId);
  const inbox = context.inbox?.find(item => item.project_id === projectId && item.channel_id === channelId);
  const taskId = branch?.source.subarea_id || field("subarea_id") || (segments[4] === "tasks" ? decode(segments[5]) : decision?.subarea_id || field("task_id"));
  const task = context.tasks?.find(item => item.project_id === projectId && item.channel_id === channelId && item.id === taskId);
  const memberName = (id: string) => context.members?.find(item =>
    item.project_id === projectId && item.channel_id === channelId && item.id === id)?.name || id;
  const attempt = segments[2] === "attempts" && decode(segments[3]);
  const tree = attempt && ["worktree", "apply-worktree", "release-worktree"].includes(segments[4]);
  const session = segments[4] === "sessions" && decode(segments[5]);
  const target = [
    kind === "quick-channels" && (context.projects?.find(item => item.id === field("project_id"))?.name ||
      field("project_id") || field("root_path") || (input.bot_group ? t("Bot 群聊") : t("空白会话"))),
    kind === "primary-chat" && "Bot " + decode(segments[1]),
    (direct || source || pin && chatId) && (chat ? t("私聊 {0} · {1}", chat.title, chat.bot_name) : chatId ? t("私聊 ") + chatId : "Bot " + field("bot_id")),
    kind === "bots" && t("工作区"),
    (kind === "schedules" || kind === "schedule-failures") && decode(segments[1]),
    (kind === "selection" || kind === "configuration") && segments[0] === "providers" && decode(segments[1]),
    kind === "routing" && field("member_id"),
    kind === "suggestions" && t("建议 ") + decode(segments[2]),
    kind === "look-around" && (segments[3] ? t("授权 ") + decode(segments[3]) : t("项目 ") + field("project_id")),
    kind === "quotas" && (field("account_id") || field("provider_id") || t("工作区")),
    kind === "accounts" && (decode(segments[2]) || field("provider_id")),
    project?.name || chat?.project_name || decision?.project_name || inbox?.project_name || (projectId && t("项目名未知（{0}）", projectId)),
    channel?.name || decision?.channel_name || inbox?.channel_name || (channelId && t("频道名未知（{0}）", channelId)),
    task?.title || (taskId && t("子区 {0}", taskId)), attempt && (tree ? t("工作树 ") : t("执行 ")) + attempt,
    write.worktreeOwner?.repository_id && t("仓库 ") + write.worktreeOwner.repository_id,
    session && t("会话 {0}", session),
  ].filter(Boolean).join(" ") || (["skills", "skill-imports", "skill-drafts", "projects", "agent-profiles", "providers"].includes(segments[0]) ? t("工作区") : t("目标未知"));
  const version = field("revision") || field("native_revision") || (Number.isInteger(input.version) && String(input.version));
  let action: WorkspaceMessage | (() => string) = actions[write.method];
  let summary = field("content") || field("name") || field("title") || field("reason");
  let warning = "";
  let blocked = "";
  let unavailable = "";
  let historyPath = "";
  let verified: Decision | undefined;
  let scope = "";
  let evidence = "";
  let danger = write.method === "DELETE";
  if (isTerminalWrite(write)) {
    action = last === "cancel" ? "取消运行" : last === "reconcile" ? "核对退出状态" : "启动";
    summary = segments[5] ? t("运行 ") + decode(segments[5]) : t("终端程序 ") + field("provider_id");
    warning = t("仅按原请求查询回执，不会重新启动或向终端发送命令。");
  } else if (kind === "quick-channels") {
    action = input.bot_group ? "创建群聊" : "创建新频道";
    if (input.bot_group) summary = field("group_name") || t("新群聊");
    if (Array.isArray(input.bot_ids)) scope = t("群聊成员　") + input.bot_ids.join(t("、"));
  } else if (pin) {
    action = input.pinned ? "置顶会话" : "取消置顶";
    if (chatId && !chat || projectId && !project) unavailable = t("暂时无法核对原会话，请重新读取后重试。");
  } else if (kind === "primary-chat") {
    action = "打开主会话";
  } else if (kind === "schedules") {
    action = last === "runs" ? "立即执行" : field("action") === "pause" ? "暂停" :
      field("action") === "resume" ? "恢复" : "停用";
    danger = action === "停用" || action === "立即执行";
    warning = t("请先查看计划和执行历史，核对结果后再重试原请求。");
  } else if (kind === "schedule-failures") {
    action = "归档";
    warning = t("归档不会恢复计划。");
  } else if (branch) {
    action = "创建分支";
    scope = t("包含原消息　") + branch.source.message_id;
    if (branch.worktree) {
      scope += t("\n独立代码工作树　仓库 ") + branch.worktree.repository_id + t("\n基准提交　") + branch.worktree.base_commit;
    }
    evidence = [t("所选 Bot　") + branch.bot_id, branch.model && [branch.model.provider_id, branch.model.model, branch.model.thinking_level]
      .filter(Boolean).join(" · ")].filter(Boolean).join("\n");
    if (chat?.read_only || projectId && context.projects && !project) {
      blocked = t("原项目已永久删除，不能再创建分支。");
    } else if (chatId && (!chat || chat.project_id !== (write.branchProject || undefined)) ||
        projectId && (!project || project.archived_at) || channel?.archived_at) {
      unavailable = t("暂时无法核对分支来源，请重新读取后重试。");
    }
  } else if (direct) {
    action = last === "direct-chats" ? "新建私聊" : last === "read" ? "更新已读位置" : "发送私聊消息";
    if (last === "reconcile") {
      action = "核对私聊执行";
      scope = t("原轮次　") + field("turn_id");
      warning = t(directReconcileWarning);
      danger = true;
    }
    evidence = [field("through_message_id") && t("读到消息　") + field("through_message_id"),
      field("reply_to_message_id") && t("回复消息　") + field("reply_to_message_id")].filter(Boolean).join("\n");
    if (!validDirectWrite(write)) blocked = t("私聊请求的范围或内容无效，请核对原请求。");
    else if (last === "direct-chats" && projectId && context.projects && !project) {
      blocked = t("原项目已不存在，不能重试新建私聊。");
    } else if (chat?.read_only === true && (last === "messages" || last === "reconcile")) {
      blocked = t("关联项目已永久删除，此私聊已只读。");
      warning = "";
    } else if (segments[1] && !chat || projectId && (!project || project.archived_at)) {
      unavailable = last === "read" ? t("暂时无法核对原私聊，已读记录已保留。") : t("暂时无法核对原私聊或项目，请重新读取后重试。");
    }
  } else if (kind === "bots" && segments[2] === "check-ins" && last === "dismiss") {
    action = "忽略主 Bot 跟进";
    summary = "Bot " + decode(segments[1]) + " · " + (input.kind === "welcome" ? t("首次问候") : field("id"));
  } else if (kind === "bots" && last === "primary") {
    action = "设为主 Bot";
    summary = "Bot " + decode(segments[1]);
  } else if (kind === "bots") {
    action = write.method === "POST" ? "新建 Bot" : "编辑 Bot";
    if (write.method === "PUT") warning = t("已加入的频道从下一轮起使用新的默认配置。频道单独设置的角色或模型保持不变。");
  } else if (kind === "members" && field("bot_id")) {
    action = write.method === "POST" ? "将 Bot 加入频道" : "编辑频道配置";
    summary = context.members?.find(member => member.bot_id === field("bot_id") && member.status === "active")?.name || field("bot_id");
    if (write.method === "PATCH") warning = t("修改仅影响此频道，从下一轮生效。");
  } else if (kind === "selection" && segments[0] === "providers") {
    const path = field("path");
    action = path ? "保存运行器选择" : "恢复默认查找方式";
    summary = path ? [field("version"), path].filter(Boolean).join(" ") : t("清除指定路径，下次使用启动参数或自动查找。");
    warning = t("重试会按原选择更改该 Agent 下次执行所用的运行器。");
    if (!segments[1] || typeof input.path !== "string") blocked = t("运行器或路径信息缺失，请返回服务商核对。");
  } else if (kind === "configuration" && segments[0] === "providers") {
    const model = field("model"), provider = field("provider");
    action = model && provider ? "保存模型选择" : "使用默认模型";
    summary = model && provider ? provider + "/" + model : t("重试将清除指定模型并重检默认配置。");
    if (!segments[1] || !write.body || (!!Object.keys(input).length && (!model || !provider))) {
      blocked = t("服务商、厂商或模型 ID 缺失，请返回服务商核对。");
    }
  } else if (segments[0] === "skill-drafts" && write.method === "POST") {
    action = "生成技能草稿";
    summary = field("title");
    warning = t("请先查看私聊结果。原请求可能已经发出，会消耗用量。");
    danger = true;
    if (!field("bot_id") || !field("description") || !field("bot_version")) blocked = t("缺少版本信息，请返回技能详情核对。");
  } else if (kind === "skills" && last === "access" && write.method === "PUT") {
    action = "修改技能使用范围";
    warning = t("请先核对当前技能范围。版本或授权已变化时，请重新选择。");
    danger = true;
    if (!segments[1] || !Number.isInteger(input.version) || !["enable", "disable", "all", "limit", "remove", "restore"].includes(field("action"))) {
      blocked = t("缺少版本信息，请返回技能详情核对。");
    }
  } else if (skill && last === "skill-imports") {
    action = field("snapshot_id") ? "更新技能" : "导入技能";
    if (input.watch_local) scope = t("监听本地更新");
    const items = Array.isArray(input.items) ? input.items : [];
    if (items.some(item => item?.directory_revision)) warning = t("重试将授权使用新目录，沿用现有监听设置。");
    summary = items.map(item => item?.name).join(t("、"));
    evidence = [field("commit") && t("Git 提交　") + field("commit"),
      ...items.map(item => [item?.name, item?.snapshot_id && t("快照 ID　") + item.snapshot_id,
        item?.content_sha256 && "SHA-256　" + item.content_sha256,
        item?.current_id && t("原快照 ID　") + item.current_id, item?.current_commit && t("原提交　") + item.current_commit,
      ].filter(Boolean).join("\n")),
    ].filter(Boolean).join("\n");
    if (!items.length || items.some(item => !item?.name || !item.snapshot_id || !item.content_sha256)) {
      blocked = t("缺少技能名称、快照 ID 或内容摘要，请重新预览导入。");
    } else if (!field("snapshot_id") && !field("location")) {
      blocked = t("本页未保留本地路径，请核对技能库后重新预览导入。");
    }
  } else if (localWatch) {
    action = input.enabled ? "开启本地更新监听" : "关闭本地更新监听";
    summary = t("目标快照 ID　") + decode(segments[1]);
    if (!segments[1] || typeof input.enabled !== "boolean") blocked = t("监听设置不完整，请返回技能详情核对。");
  } else if (skill && last === "rollback") {
    action = "回滚技能";
    danger = true;
    scope = t("原快照 ID　") + field("current_id");
    summary = t("目标快照 ID　") + decode(segments[1]);
    evidence = [field("current_commit") && t("原提交　") + field("current_commit"),
      write.skillCommit && t("目标提交　") + write.skillCommit].filter(Boolean).join("\n");
    warning = field("current_id") === decode(segments[1]) ? t("重试将恢复首次归档提交，正文和资源不变。") :
      t("重试会将技能正文和资源一起恢复到目标版本。");
    if (!field("current_id") || !segments[1]) blocked = t("缺少版本信息，请返回技能详情核对。");
  } else if (skill) {
    const origin = field("promote_from");
    action = origin ? "提升为全局技能" : projectId ? "保存技能草稿" : "保存全局技能";
    scope = field("name");
    summary = origin ? t("原快照 ID　") + origin : field("content");
    if (origin && write.skillChecksum) evidence = t("原快照 SHA-256　") + write.skillChecksum;
    if (origin) warning = t("重试会将原快照的正文保存到全局技能库。");
    if (origin && !projectId) blocked = t("缺少来源项目，请返回项目技能核对。");
  } else if (kind === "repositories") {
    action = last === "trust" ? "撤销脚本信任" : write.method === "DELETE" ? "移除仓库" : write.method === "POST" ? "添加仓库" : "修改仓库";
    summary = [field("name") || decode(segments[3]), field("root_path") || field("setup_path")].filter(Boolean).join(" ");
    if (write.method === "DELETE" && last !== "trust") warning = t("移除仓库会撤销脚本信任，保留本机目录。");
  } else if (last === "project-experiences" && write.method === "POST") {
    action = "保存经验";
    scope = [field("problem"), field("component"), field("applicable_version")].filter(Boolean).join(" ");
    summary = [field("decision"), field("conditions")].filter(Boolean).join("\n");
    evidence = [
      t("原始消息　") + (field("original_message_id") || t("未知")),
      field("confirmation_message_id") && t("确认消息　") + field("confirmation_message_id"),
      field("report_id") && t("任务报告　") + field("report_id"),
    ].filter(Boolean).join("\n");
    if (!projectId || !channelId || !field("original_message_id")) blocked = t("缺少来源频道或原始消息，请返回项目经验核对。");
  } else if (kind === "retire" && segments[2] === "project-experiences") {
    const experience = decode(segments[3]);
    const message = field("retirement_message_id");
    action = "按原决定停用";
    danger = true;
    scope = t("经验 ID　") + (experience || t("未知"));
    summary = [
      t("决定消息　") + (message || t("未知")),
      field("replacement_version") && t("替代版本　") + field("replacement_version"),
      field("report_id") && t("报告 ID　") + field("report_id"),
    ].filter(Boolean).join("\n");
    warning = t("重试会按原决定停用这条经验。来源与原结论仍可查看。");
    if (!experience || !message || !projectId) blocked = t("原经验或决定消息不完整，请返回项目经验核对。");
  } else if (kind === "share" && segments[2] === "project-experiences") {
    action = "排队投递";
    const recipient = field("recipient_member_id");
    const name = memberName(recipient);
    scope = t("接收成员　") + (name === recipient ? recipient : name + " " + recipient);
    summary = t("经验 ID　") + (decode(segments[3]) || t("未知"));
    warning = t("按原频道和成员重试，系统会核对该成员能否查看来源。");
    if (!recipient) blocked = t("缺少原接收成员，请回到项目经验核对。");
  } else if (last === "compact" || last === "recover-compaction") {
    action = last === "compact" ? "请求压缩" : "建立替代会话并继续";
    warning = last === "compact" ? t("重试可能启动该会话的压缩。请求送达后仍需查看压缩结果。") :
      t("核实原进程已退出后，重试可能建立替代会话。原记录和压缩覆盖位置将保留。");
    if (!session || !projectId || !channelId) blocked = t("原会话范围不完整，请返回频道核对。");
  } else if (kind === "look-around") {
    action = write.method === "DELETE" ? "撤销授权" : last === "inspect" ? "立即巡检" : "授权只读巡检";
    if (last === "inspect") warning = t("原请求可能已调用模型并产生费用，请先核对巡检记录。");
    if (last === "grants") summary = [t("频道 ") + field("channel_id"), "Bot " + field("bot_id"), field("provider_id"), field("model")].join(" · ");
  } else if (kind === "suggestions") {
    const review = field("action");
    if (review === "accept") action = "采纳";
    else if (review === "defer") action = "延后";
    else if (review === "ignore") action = "忽略";
    else blocked = t("建议操作不明，请返回主动建议核对。");
    if (review === "accept") warning = t("采纳会创建任务，指派给提出建议的 Bot 并开始执行。");
    if (review === "defer") summary = t("延后至 ") + field("until");
  } else if (kind === "routing") {
    summary = [input.auto_account ? t("允许切换账号") : t("不切换账号"), input.auto_provider ? t("允许切换服务商") : t("不切换服务商")].join(" ");
  } else if (kind === "quotas") {
    action = last === "refresh" ? "刷新" : last === "dismiss" ? "关闭提醒" : "保存监控设置";
  } else if (kind === "accounts") {
    summary = field("label");
    if (write.method === "DELETE") action = "移除";
    else if (input.reauth) action = "更新登录";
    else if (typeof input.paused === "boolean") action = input.paused ? "暂停" : "恢复";
    else if (typeof input.default === "boolean") action = input.default ? "设为默认" : "恢复本机默认";
    else if (typeof input.priority === "number") action = () => t("调整到第 {0} 位", input.priority);
  } else if (last === "answer") {
    if (source && chat?.read_only) {
      blocked = t("关联项目已永久删除，此私聊已只读。");
    } else if (!context.decisions) {
      unavailable = t("暂时无法核对原问题，请重新读取后重试。");
    } else if (source && !chat) {
      unavailable = t("暂时无法核对原私聊，请重新读取后重试。");
    } else if (source && chat) {
      if (write.method !== "POST" || !validDirectAnswer(answer)) {
        blocked = t("私聊答复的范围或内容无效，请核对原请求。");
      } else if (!found && !history) {
        historyPath = directPath(chat.id) + "/decisions";
        unavailable = t("暂时无法核对原问题，请重新读取后重试。");
      } else if (!decision || !inQuestionChat(decision, chat) || history?.some(item => !inQuestionChat(item, chat))) {
        unavailable = t("原问题与私聊不符，暂时无法核对答复。");
      } else if (!same) {
        blocked = t("未找到原版本的问题，请核对最新事项。");
      } else if (same.status === "answered") {
        if (confirmedAnswer(write.path, answer, same)) verified = same;
        else unavailable = t("私聊回执与原答复不符，请到收件箱核对。");
      } else if (same.status === "open" && same.question.permission && !same.question.facts) {
        unavailable = t("暂时无法核实原操作，请重新读取后重试。");
      } else if (!canRetryAnswer(same, answer)) {
        blocked = t("无法确认原事项仍可作答，请在收件箱核对最新状态。");
      }
    } else if (!same || same.status !== "open" || (same.expires_at && !(Date.parse(same.expires_at) > Date.now()))) {
      blocked = t("无法确认原事项仍可作答，请在收件箱核对最新状态。");
    } else if (answer.option_index !== undefined && (same.unavailable_option_indices?.includes(answer.option_index) ||
        !same.question.options?.[answer.option_index])) {
      blocked = t("原选项已不可用，请回到原题核对。");
    }
    summary = answerSummary(answer, !unavailable && !blocked ? same?.question : undefined);
    if (verified) {
      action = "核对已答回执";
      warning = t("私聊中已有相同答复，核对后只清除本机暂存，不会再次发送。");
    } else if (answer.permission) {
      action = "单次授权";
      warning = answer.permission === "allow_once" ? t("仅允许本次操作，可能立即执行。") : t("拒绝本次操作，不授予权限。");
      if (!unavailable && !blocked && (!same?.question.permission || !same.question.facts)) blocked = t("无法核实原操作，请查看运行记录。");
      danger = true;
    } else if (answer.member_id) {
      warning = t("交给 {0} 接手。{1}", memberName(answer.member_id), answer.permanent ? t("同时将临时成员转为固定成员。") : "");
    } else if (same?.question.options?.[answer.option_index ?? -1]?.effect === "cancel") {
      warning = t("重试可能取消任务。");
      danger = true;
    }
  } else if (kind === "dead-letters") {
    const items = Array.isArray(input.items) ? input.items : [];
    action = input.action === "archive" ? "归档死信" : items.some(item => item?.recipient_member_ids?.length) ? "改派并重放" : "重放死信";
    summary = items.map(item => [item?.id, Array.isArray(item?.recipient_member_ids) &&
      item.recipient_member_ids.map(memberName).join(t("、"))].filter(Boolean).join(" · ")).join("\n");
    warning = input.action === "archive" ? t("归档后仍可查询原文和历史。") : t("重试沿用原目标和处理记录。请到死信中心核对投递结果。");
    if (last !== "actions" || !["replay", "archive"].includes(field("action")) || !items.length || items.some(item => !item?.id)) {
      blocked = t("处理记录不完整，请到死信中心核对。");
    }
  } else if (last === "messages" || last === "reroute") {
    const ids = Array.isArray(input.recipient_member_ids) ? input.recipient_member_ids.filter(id => typeof id === "string") : [];
    scope = [
      ids.length ? t("原收件人　") + ids.map(memberName).join(t("、")) : last === "reroute" ? t("沿用上次安排") : "",
      Array.isArray(input.attachment_ids) && input.attachment_ids.length ? t("{0} 个附件", input.attachment_ids.length) : "",
      Array.isArray(input.references) && input.references.length ? t("{0} 项引用", input.references.length) : "",
    ].filter(Boolean).join(" ");
    evidence = [field("queue_turn_id") && t("排队轮次　") + field("queue_turn_id"),
      field("steer_turn_id") && t("补充轮次　") + field("steer_turn_id"),
      field("reply_to_message_id") && t("回复消息　") + field("reply_to_message_id")].filter(Boolean).join("\n");
  } else if (kind === "executor-switch") {
    const force = field("action") === "force";
    action = force ? "立即切换" : field("action") === "cancel" ? "取消等待" : "等待本轮结束后切换";
    const model = input.target as Record<string, unknown> | undefined;
    summary = [model?.provider_id, model?.model, model?.thinking_level].filter(value => typeof value === "string").join(" ");
    evidence = [t("原运行　") + field("turn_id"), field("switch_id") && t("切换请求　") + field("switch_id")].filter(Boolean).join("\n");
    if (force) warning = t("重试可能中断本轮工作。确认原进程退出后才能接续。");
    danger = force;
  } else if (last === "restore" && taskId) {
    action = field("cancelled_at") ? "恢复任务" : "重试任务";
    warning = t("重试可能启动新一轮执行，请核对任务的最新状态。");
    evidence = field("cancelled_at") ? t("停止时间　") + field("cancelled_at") : t("原执行　") + field("active_attempt_id");
  } else if ((last === "dependencies" || last === "subareas" || last === "tasks") && Array.isArray(input.depends_on)) {
    action = last === "dependencies" ? "保存依赖" : "创建并等待前置";
    scope = input.depends_on.length ? t("前置任务　") + input.depends_on.map(id => context.tasks?.find(item =>
      item.project_id === projectId && item.channel_id === channelId && item.id === id)?.title || id).join(t("、")) : t("移除全部前置任务");
    warning = t("没有未完成的前置任务时，任务可能立即开始。");
  } else if (stopTask) {
    action = "停止整个任务";
    warning = t("重试可能撤销当前委托、取消分派，并向相关活动轮次请求取消。执行资源与工作树状态请另查。");
    danger = true;
  } else if (attempt && last === "cancel") {
    action = "请求取消本轮执行";
    warning = t("仅请求取消本轮执行。最终状态请查执行记录。");
    danger = true;
  } else if (last === "attempts" && taskId && field("switch_id")) {
    action = "重试切换";
    evidence = t("切换请求　") + field("switch_id") + t("\n原执行　") + field("active_attempt_id");
    warning = t("按原切换目标重试。请先核对任务是否已开始新的执行。");
  } else if (last === "attempts" && taskId) {
    action = "启动新一轮执行";
    warning = t("重试原请求可能启动新一轮执行。请先核对任务和已有记录。");
  } else if (sync) {
    action = "核对同步副本";
    warning = t("重试会核对原同步结果，必要时继续创建副本。不会更改源分支、运行模型或发布。");
    const name = typeof write.syncRepositoryName === "string" && write.syncRepositoryName.trim();
    const commit = write.worktreeOwner?.sync?.target_commit;
    scope = [name && t("仓库 ") + name, typeof commit === "string" && t("目标提交 ") + commit.slice(0, 10)].filter(Boolean).join(" · ");
    if (!validSyncRequest(write.worktreeOwner, write.body, write.path)) blocked = t("缺少原工作树、封存或计划版本，请返回任务核对。");
    evidence = t("目标提交　") + (commit ?? "") + t("\n同步计划　") + field("merge_version");
  } else if (last === "apply-worktree") {
    action = "写入分支";
    warning = field("new_branch") ? t("可能继续写入新分支 {0}。", field("new_branch")) :
      write.worktreeBranch ? t("可能继续写入原目标分支 {0}。", write.worktreeBranch) : t("请在任务工作树中重新读取变更并核对原目标分支。");
    if (!version) blocked = t("缺少原工作树版本，请回到任务重新读取变更。");
    evidence = field("message");
    danger = true;
  } else if (last === "publication") {
    const operation = field("action");
    if (isPublicationAction(operation)) action = () => publicationActions[operation];
    blocked = t("请先在任务工作树中核对 GitHub 状态。此处不重发操作，清除记录不会撤销远端变更。");
  } else if (last === "discard") {
    warning = t("将丢弃整个工作树，包括未跟踪和已忽略的内容，无法撤销。仅按已核对的范围重试。");
    summary = field("confirmation");
    if (!summary || !version) blocked = t("缺少原确认短语或版本，请回到任务核对丢弃范围。");
    danger = true;
  } else if (last === "release-worktree") {
    warning = t("重试将申请释放本轮工作树，检查通过后移除。");
  } else if (last === "reconcile") {
    action = "核验进程";
    warning = t("可能结算此次执行并释放执行锁。请先核对进程和原生执行变更。");
    if (input.process && typeof input.process === "object") {
      const process = input.process as Record<string, unknown>;
      if (typeof process.pid === "number" && typeof process.started_at === "string") {
        evidence = t("进程 PID {0} 启动于 {1}", process.pid, process.started_at);
      }
    }
    danger = true;
  } else if (last === "delegations") {
    action = "委派工作";
    summary = field("question");
    scope = t("原协作成员　") + memberName(field("delegate_member_id"));
    warning = t("按原请求核对登记结果。若尚未登记，将按当前有效分派登记。");
    if (!field("delegate_member_id") || !summary.trim()) blocked = t("原协作成员或问题缺失，请返回任务核对。");
  } else if (last === "handbacks") {
    action = "回交协调员";
    summary = field("report");
    warning = t("原请求只包含回交说明。若尚未登记，将按当前策略交给协调员，请先核对接收人。");
    if (!summary.trim()) blocked = t("缺少原回交说明，请返回任务核对。");
  } else if (last === "work-inputs") {
    warning = t("正文将记入子区并排队交给负责人。") + (field("constraint") ? t("修改约束还会更新版本、重新分派并通知成员。") : "");
    if (field("constraint")) scope = (input.constraint_mode === "replace" ? t("替换约束　") : t("追加约束　")) + field("constraint");
  } else if (write.method === "DELETE") {
    summary = field("confirm_name") || (kind === "members" && last ? memberName(decode(last) || last) : "");
    if (kind === "channels" || kind === "projects") {
      action = "永久删除";
      warning = t("将永久删除{0}中的消息、任务和附件，保留审计记录与本机项目目录。", kind === "projects" ? t("项目及其频道") : t("频道"));
      if (kind === "projects") warning = t("{0}{1}", warning, t(projectChatWarning));
      const original = kind === "projects" ? project : channel;
      if (!summary || (original && original.name !== summary)) {
        blocked = t("请返回原设置核对删除对象和名称。");
      }
    } else if (kind === "members") {
      action = "移出频道";
      warning = t("将移出该成员，未完任务可能等待交接，待执行委派可能停止。");
    } else if (kind === "agent-profiles") action = "归档";
  } else if (typeof input.archived === "boolean") {
    action = input.archived ? "归档" : "恢复";
    if (input.archived) warning = t("归档后只能查看历史记录。");
  }
  if ((kind === "suggestions" || kind === "look-around") && write.inspectionTarget) {
    const { member_id, bot_id, provider_id, model } = write.inspectionTarget;
    scope = [memberName(member_id), "Bot " + bot_id, provider_id + " / " + model].join(" · ");
  }
  if (last === "messages" && input.queue_turn_id) action = "排队发送";
  if (last === "messages" && input.steer_turn_id) action = "补充本轮";
  if (last === "subareas" && input.assignee_member_id && !input.depends_on) action = "创建并开始";
  if (last === "subareas" && typeof input.initial_budget_usd === "number") {
    scope = [scope, t("任务消费上限 {0} 美元", input.initial_budget_usd)].filter(Boolean).join("\n");
  }
  if ((last === "subareas" || last === "tasks") && Array.isArray(input.repository_ids)) {
    scope = [scope, t("仓库顺序　") + input.repository_ids.join(t("、"))].filter(Boolean).join("\n");
  }
  if (!direct && !source && !unavailable && (project?.archived_at || channel?.archived_at) &&
      !(kind === "look-around" && write.method === "DELETE") && action !== "恢复" && action !== "永久删除" && action !== "归档") {
    blocked = t("原范围已归档，请回到项目或频道核对。");
  }
  return { target, resource, action: typeof action === "function" ? action() : t(action), summary, version, warning, danger,
    blocked, unavailable, scope, evidence, historyPath, verified, decision: unavailable || blocked ? undefined : same };
}
