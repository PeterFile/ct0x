import type { Message, RunChanges } from "../../api/types";
import "./write-receipt.css";

const correction = "更正上一条消息中的写入结果。";
const conflict = "以下改动有冲突或需要核对，未写入项目。\n";
const written = "已写入 ";
const checks = new Map([
  ["副本或恢复目录身份变化，未写入项目", "副本或恢复目录身份变化，未写入项目。"],
  ["副本中存在无法核实的路径，已保留原文件", "部分路径无法核实，已保留原文件。"],
  ["无法完整核对项目副本，请检查目录身份、文件类型和大小", "无法完整核对项目副本，请检查目录身份、文件类型和大小。"],
  ["无法核对同一要求下其他成员的写入记录", "无法核对同一要求下其他成员的写入记录。"],
]);

function excerpt(text: string, limit: number) {
  const bytes = new TextEncoder().encode(text);
  return bytes.length <= limit ? text : new TextDecoder().decode(bytes.subarray(0, limit), { stream: true }) + "…";
}

function FileList({ paths }: { paths: string }) {
  const cropped = paths.endsWith("…");
  if (paths.length <= 140 && !cropped) return <p>已写入 <code>{paths}</code></p>;
  return <details>
    <summary>展开已写入文件{cropped && " · 清单已截断"}</summary>
    <code>{paths}</code>
  </details>;
}

function reason(text: string) {
  if (text === "同一要求已有这份文件的写入记录，缺少完成回执，已保留当前版本") return "已有写入记录，缺完成回执，已保留当前版本。";
  if (text === "同一要求下写入的文件随后又有变化，无法确认当前版本的来源，已保留原文件") {
    return "同一要求下写入的文件又有变化，来源无法确认，已保留原文件。";
  }
  const prior = text.match(/^(.+)已在本轮先写入这个文件，保留两个版本供核对$/u);
  return prior ? prior[1] + "先写入，已保留两个版本。" : text;
}

export function writeReceipt(message: Message, records?: RunChanges[]) {
  if (message.source_kind !== "member" || message.reply_steps?.question_message_id || !message.content) return;
  const corrected = message.content.startsWith(correction);
  const body = corrected ? message.content.slice(correction.length) : message.content;
  if (!body.startsWith(written) && !body.startsWith(conflict)) return;
  if (corrected && (!message.reply_to_message_id || message.quoted_source_kind !== "member")) return;
  const run = records?.length === 1 ? records[0] : undefined;
  const id = run?.run_id || message.reply_steps?.turn_id;
  if (!id || records && !run || message.reply_steps && message.reply_steps.turn_id !== id) return;
  if (run && (run.source !== "native" || run.reply_message_id !== message.id || run.member_id !== message.sender_id ||
    run.project_id !== message.project_id || run.channel_id !== message.channel_id || run.task_id !== (message.task_id ?? "") ||
    run.files.some(file => file.attribution !== "isolated" && file.attribution !== "conflict"))) return;
  const files = run?.files ?? [];
  const installed = files.filter(file => file.attribution === "isolated").map(file => JSON.stringify(file.path)).join("、");
  const paths = excerpt(installed, 4096);
  const issues = files.filter(file => file.attribution === "conflict").map(file => JSON.stringify(file.path));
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
  const scope = checks.get(lines[0]);
  if (scope) lines.shift();
  const cropped = report.endsWith("…") && new TextEncoder().encode(report).length >= 16384;
  const last = cropped ? lines.pop() : undefined;
  if ((!scope && !issues.length) || (!cropped && lines.length !== issues.length) || lines.length > issues.length ||
    lines.some((line, i) => !line.startsWith(issues[i] + " ") || line.length <= issues[i].length + 1)) return;
  return <div className="write-receipt">
    {corrected && <strong>更正上一条消息的写入结果</strong>}
    <p className="write-outcome">
      <strong>未写入，需核对</strong>{paths && <span>部分文件已写入</span>}{cropped && <span>问题清单已截断</span>}
    </p>
    {scope && <p>{scope}</p>}
    {!!lines.length && <ul>{lines.map((line, i) => <li key={i}>
      <code>{issues[i]}</code> · {reason(line.slice(issues[i].length + 1))}
    </li>)}</ul>}
    {last && <p>{last}</p>}
    {paths && <FileList paths={paths} />}
    <details>
      <summary>已保留本轮文件 · 恢复位置</summary>
      <p>工作台数据目录下的 <code>{location}</code></p>
      <p><code>work</code>　成员版本</p>
      <p><code>recovery</code>　基线和写入记录</p>
    </details>
    <details>
      <summary>原始回执</summary>
      <p>{message.content}</p>
    </details>
  </div>;
}
