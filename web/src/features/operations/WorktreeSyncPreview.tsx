import type { WorktreeThreeWayPlan } from "../../api/types";
import { branchName } from "./WorktreeConfirmation";

type Props = { plan?: WorktreeThreeWayPlan; branch: string; error?: string; ready: boolean };

export function WorktreeSyncPreview({ plan, branch, error, ready }: Props) {
  if (error) return <p role="alert">同步预览失败。{error} 请重新读取变更。</p>;
  if (!plan) return <p role="status">正在预览与 <code>{branch}</code> 的同步结果…</p>;
  if (!ready) return <p role="status" className="worktree-blocked">
    {plan.sync_reason || plan.message || "无法核实同步条件。请重新读取变更。"}
  </p>;
  return <>
    <p role="status">以 <code>{branchName(plan.branch)}</code> 的最新提交 <code>{plan.target_commit.slice(0, 10)}</code> 创建新副本，保留原副本。</p>
    <p>{plan.state === "unchanged" ? "该提交已包含全部改动，新副本没有待合回的变更。" : "本轮改动会带到新副本中。"}
      不更改源分支，不运行初始化或模型，也不合回或发布。</p>
  </>;
}
