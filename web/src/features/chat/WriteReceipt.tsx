import { t } from "../../i18n/chat";
import type { Message, RunChanges } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import "./write-receipt.css";

const correction = "更正上一条消息中的写入结果。";
const conflict = "以下改动有冲突或需要核对，未写入项目。\n";
const written = "已写入 ";
const checks = new Map([
  ["副本或恢复目录身份变化，未写入项目", () => t("副本或恢复目录身份变化，未写入项目。")],
  ["副本中存在无法核实的路径，已保留原文件", () => t("部分路径无法核实，已保留原文件。")],
  ["无法完整核对项目副本，请检查目录身份、文件类型和大小", () => t("无法完整核对项目副本，请检查目录身份、文件类型和大小。")],
  ["无法核对同一要求下其他成员的写入记录", () => t("无法核对同一要求下其他成员的写入记录。")],
]);

function excerpt(text: string, limit: number) {
  const bytes = new TextEncoder().encode(text);
  return bytes.length <= limit ? text : new TextDecoder().decode(bytes.subarray(0, limit), { stream: true }) + "…";
}

function FileList({ paths }: { paths: string }) {
  const cropped = paths.endsWith("…");
  if (paths.length <= 140 && !cropped) return <p>{t("已写入")} <code>{paths}</code></p>;
  return <Disclosure variant="plain" label={<>{t("展开已写入文件")}{cropped && t(" 清单已截断")}</>}>
    <code>{paths}</code>
  </Disclosure>;
}

const fileIssues = [
  "删除或移动的去向未核实",
  "无法核实基线、成员版本或移动目标",
  "原有未提交、暂存或未跟踪的文件受到保护",
  "当前版本与本轮修改冲突，无法安全合并",
  "项目中已有同名文件，保留两个版本",
] as const;

function reason(text: string) {
  const issue = fileIssues.find(item => item === text);
  if (issue) return t(issue);
  const overlap = text.match(/^我和(.+)(的修改重叠|新建了同名文件)，已保留两个版本$/u);
  if (overlap) return overlap[2] === "的修改重叠"
    ? t("我和{0}的修改重叠，已保留两个版本", overlap[1])
    : t("我和{0}新建了同名文件，已保留两个版本", overlap[1]);
  if (text === "同一要求已有这份文件的写入记录，缺少完成回执，已保留当前版本") return t("已有写入记录，缺完成回执，已保留当前版本。");
  if (text === "同一要求下写入的文件随后又有变化，无法确认当前版本的来源，已保留原文件") {
    return t("同一要求下写入的文件又有变化，来源无法确认，已保留原文件。");
  }
  const prior = text.match(/^(.+)已在本轮先写入这个文件，保留两个版本供核对$/u);
  return prior ? prior[1] + t("先写入，已保留两个版本。") : undefined;
}

export function writeReceipt(message: Message, records?: RunChanges[]) {
  if (message.source_kind !== "member" || message.reply_steps?.question_message_id || !message.content) return;
  const corrected = message.content.startsWith(correction);
  const body = corrected ? message.content.slice(correction.length) : message.content;
  if (!body.startsWith(written) && !body.startsWith(conflict)) return;
  if (corrected && (!message.reply_to_message_id || message.quoted_source_kind !== "member")) return;
  const run = records?.length === 1 ? records[0] : undefined;
  const id = run?.run_id || message.reply_steps?.turn_id;
  if (!id || !/^[a-zA-Z0-9_-]+$/.test(id) || records && !run || message.reply_steps && message.reply_steps.turn_id !== id) return;
  if (run && (run.source !== "native" || run.reply_message_id !== message.id || run.member_id !== message.sender_id ||
    run.project_id !== message.project_id || run.channel_id !== message.channel_id || run.task_id !== (message.task_id ?? "") ||
    run.files.some(file => file.attribution !== "isolated" && file.attribution !== "conflict"))) return;
  const files = run?.files ?? [];
  const installed = files.filter(file => file.attribution === "isolated").map(file => JSON.stringify(file.path)).join("、");
  const paths = excerpt(installed, 4096);
  const issues = files.filter(file => file.attribution === "conflict").map(file => JSON.stringify(file.path));
  if (run?.attribution && run.attribution !== (issues.length ? "conflict" : "isolated")) return;
  if (body.startsWith(written)) {
    if (corrected || !paths || issues.length || body !== written + paths) return;
    return <div className="write-receipt"><FileList paths={paths} /></div>;
  }
  const location = "parallel/" + id;
  const suffix = (paths ? "\n" + written + paths : "") +
    "\n工作台数据目录下的 " + location + " 保留了本轮文件，work 是我的版本，recovery 是基线和写入记录。";
  if (!body.endsWith(suffix)) return;
  const report = body.slice(conflict.length, -suffix.length);
  const lines = report.split("\n");
  const scope = checks.get(lines[0])?.();
  if (scope) lines.shift();
  const length = new TextEncoder().encode(report).length;
  const cropped = report.endsWith("…") && length >= 16384 && length <= 16387;
  if (length > 16384 && !cropped) return;
  const last = cropped ? lines.pop() : undefined;
  if (last) {
    if (lines.length >= issues.length) return;
    const path = issues[lines.length] + " ";
    const prefix = last.slice(0, -1);
    if (!path.startsWith(prefix) && !prefix.startsWith(path)) return;
  } else if (lines.length !== issues.length) return;
  if (!scope && !issues.length) return;
  const reasons = lines.map((line, i) => line.startsWith(issues[i] + " ") && reason(line.slice(issues[i].length + 1)));
  if (reasons.some(value => !value)) return;
  return <div className="write-receipt">
    {corrected && <strong>{t("更正上一条消息的写入结果")}</strong>}
    <p className="write-outcome">
      <strong>{t("未写入，需核对")}</strong>
      {paths && <span>{t("部分文件已写入")}{paths.endsWith("…") && t(" 写入清单已截断")}</span>}
      {cropped && <span>{t("问题清单已截断")}</span>}
    </p>
    {scope && <p>{scope}</p>}
    <Disclosure variant="plain" label={t("已保留本轮文件 恢复位置")}>
      <p>{t("工作台数据目录下的")} <code>{location}</code></p>
      <p><code>work</code>　{t("成员版本")}</p>
      <p><code>recovery</code>　{t("基线和写入记录")}</p>
    </Disclosure>
    {!!reasons.length && <ul>{reasons.map((text, i) => <li key={i}>
      <code>{issues[i]}</code> {text}
    </li>)}</ul>}
    {last && <p>{last}</p>}
    {paths && <FileList paths={paths} />}
    <Disclosure variant="plain" label={t("原始回执")}>
      <p>{message.content}</p>
    </Disclosure>
  </div>;
}
