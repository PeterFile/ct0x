import { useState } from "react";
import { errorText, request } from "../../api/client";
import type { LiveRunActivity } from "../../api/liveActivity";
import type { Attempt, Member } from "../../api/types";
import { MessageContent } from "./MessageContent";
import type { PreviewReference } from "./MessageContent";

const statuses = {
  starting: "等待启动",
  running: "执行中",
  cancel_requested: "等待停止回执",
  unknown: "运行结果待核对",
  not_started: "运行未能启动",
  succeeded: "已完成",
  failed: "运行失败",
  aborted: "已停止",
  truncated: "回复未完成",
  failed_reconciled: "运行失败",
  aborted_after_crash: "已停止",
};

const phases = {
  thinking: "正在思考",
  responding: "正在回复",
  working: "正在执行",
  awaiting_receipt: "执行中，等待提供方回执",
  checking_receipt: "正在核对执行回执",
};
const actions = { read: "读取文件", write: "写入文件", edit: "编辑文件", command: "运行命令", connector: "调用连接器", tool: "调用工具" };
const toolStatus = { pending: "等待执行", running: "进行中", succeeded: "已完成", failed: "失败" };

function activeCard(run: LiveRunActivity) {
  return !run.closed;
}

function recentFailure(run: LiveRunActivity) {
  return run.closed && (run.state === "failed" || run.state === "not_started" || run.state === "truncated" || run.state === "unknown" || run.state === "failed_reconciled");
}

export function LiveActivity({ activity, fresh, path, names, onPreview, onSteer, steerMember, steerEnabled }: {
  activity: ReadonlyMap<string, LiveRunActivity>;
  fresh: boolean;
  path: string;
  names: ReadonlyMap<string, Member>;
  onPreview: (reference: PreviewReference) => void;
  onSteer?: (run: LiveRunActivity) => void;
  steerMember?: string;
  steerEnabled?: boolean;
}) {
  const active = [...activity.values()].filter(activeCard);
  const failures = [...activity.values()].filter(recentFailure).slice(-2);
  const runs = [...failures, ...active];
  if (!runs.length) return null;
  return <section className="chat-activity" aria-label="当前运行">
    {runs.map(run => <RunCard key={run.turn_id} run={run} path={path} onPreview={onPreview} fresh={fresh}
      member={names.get(run.member_id)?.name || "成员"}
      onSteer={onSteer && fresh && run.steerable && (!steerMember || steerMember === run.member_id) ? () => onSteer(run) : undefined}
      steerEnabled={steerEnabled} />)}
  </section>;
}

function RunCard({ run, path, member, fresh, onPreview, onSteer, steerEnabled }: {
  run: LiveRunActivity;
  path: string;
  member: string;
  fresh: boolean;
  onPreview: (reference: PreviewReference) => void;
  onSteer?: () => void;
  steerEnabled?: boolean;
}) {
  const [stopping, setStopping] = useState(false);
  const [error, setError] = useState("");
  const [acknowledged, setAcknowledged] = useState(false);
  const ongoing = !run.closed && (run.state === "starting" || run.state === "running");
  const checkingReceipt = run.phase === "awaiting_receipt" || run.phase === "checking_receipt";
  const showPhase = !run.state || run.state === "running" || (run.state === "starting" && checkingReceipt);
  const status = ongoing && acknowledged ? statuses.cancel_requested :
    showPhase && run.phase ? phases[run.phase] : run.state ? statuses[run.state] : "等待进度";

  async function stop() {
    const project = path.slice(0, path.lastIndexOf("/channels/"));
    setStopping(true);
    setError("");
    try {
      const receipt = await request<Attempt>(`${project}/attempts/${encodeURIComponent(run.attempt_id || run.turn_id)}/cancel`, { method: "POST", body: null });
      if (receipt.state === "cancel_requested") setAcknowledged(true);
    } catch (failure) {
      setError(errorText(failure));
    } finally {
      setStopping(false);
    }
  }

  return <article className="chat-run" data-state={run.state}>
    <header>
      <strong>{member}</strong>
      <span role="status">{fresh || run.closed ? status : "正在恢复运行进度"}</span>
      {run.state === "running" && !acknowledged && onSteer &&
        <button type="button" disabled={!steerEnabled} onClick={onSteer}>补充到当前回复</button>}
      {ongoing && !acknowledged && <button type="button" className="chat-stop" disabled={stopping || !fresh} onClick={() => void stop()}>
        {stopping ? "正在请求停止…" : "停止运行"}
      </button>}
    </header>
    {run.reason && <p className="chat-run-reason">{run.reason}</p>}
    {run.cropped && <p className="muted">显示最新片段</p>}
    {run.text && <div className="chat-run-text"><MessageContent content={run.text} path={path} onPreview={onPreview} /></div>}
    {!!run.tools.length && <details>
      <summary>工具进度 <span>{run.tools.filter(tool => tool.state === "succeeded" || tool.state === "failed").length}/{run.tools.length}</span></summary>
      <ul>{run.tools.map(tool => <li key={tool.index}>
        <div className="chat-tool-description">
          <span>{tool.name || actions[tool.kind]}</span>
          {tool.summary && <span className="chat-tool-summary">{tool.summary}</span>}
        </div>
        <span>{toolStatus[tool.state]}</span>
      </li>)}</ul>
    </details>}
    {error && <p role="alert">{error}</p>}
  </article>;
}
