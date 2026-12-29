import { t } from "../../i18n/tasks";
import type { WorktreeThreeWayPlan } from "../../api/types";
import { branchName } from "./WorktreeConfirmation";

type Props = { plan?: WorktreeThreeWayPlan; branch: string; error?: string; ready: boolean };

export function WorktreeSyncPreview({ plan, branch, error, ready }: Props) {
  if (error) return <p role="alert">{t("同步预览失败。{0} 请重新读取变更。", error)}</p>;
  if (!plan) return <p role="status">{t("正在预览与")} <code>{branch}</code> {t("的同步结果…")}</p>;
  if (!ready) return <p role="status" className="worktree-blocked">
    {plan.sync_reason || plan.message || t("无法核实同步条件。请重新读取变更。")}
  </p>;
  return <>
    <p role="status">{t("以")} <code>{branchName(plan.branch)}</code> {t("的最新提交")} <code>{plan.target_commit.slice(0, 10)}</code> {t("创建新副本，保留原副本。")}</p>
    <p>{plan.state === "unchanged" ? t("该提交已包含全部改动，新副本没有待合回的变更。") : t("本轮改动会带到新副本中。")}
      {t("不更改源分支，不运行初始化或模型，也不合回或发布。")}</p>
  </>;
}
