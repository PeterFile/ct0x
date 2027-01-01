import { useRef, useState } from "react";
import type { AgentRun } from "../api/types";
import { RunFiles, useRunFiles } from "../features/changes/RunFiles";
import { useRead, type PanelContext } from "../features/operations/shared";
import { OpenTrace } from "../features/trace/OpenTrace";
import type { RunTrace } from "../features/trace/models";

type Props = Pick<PanelContext, "request" | "revision" | "onMessageJump"> & {
  runId: string;
  memberLabel?: string;
  overview?: boolean;
};

export function TraceHost({ runId, memberLabel, overview, ...props }: Props) {
  const context = { ...props, members: [] };
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const path = "/api/v1/me/agent-runs/" + runId;
  const { data: run } = useRead<AgentRun>(context, path, true);
  const graph = useRead<RunTrace>(context, open && run?.channel_id ? path + "/trace" : undefined, true);
  const files = useRunFiles(context, run);
  return <section aria-label="消息">
    <button type="button">返回对话</button>
    {run && <>
      <button ref={trigger} type="button" aria-expanded={open} onClick={() => setOpen(!open)}>查看追踪</button>
      {!open && <RunFiles run={run} files={files} />}
      {open && (graph.error ? <p role="alert">读取失败</p> : (!run.channel_id || graph.data) &&
        <OpenTrace trigger={trigger} run={run} context={context} graph={graph.data} files={files}
          initialRunID={overview ? "" : run.id} memberLabel={memberLabel ?? run.member_name} onClose={() => setOpen(false)} />)}
    </>}
  </section>;
}
