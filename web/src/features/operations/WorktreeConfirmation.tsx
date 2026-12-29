import { t } from "../../i18n/tasks";
import { useId } from "react";
import { Disclosure } from "../../ui/Accordion";
import type { WorktreeApplyInput, WorktreeThreeWayPlan } from "../../api/types";
import { Input } from "../../ui/Input";
import { Select } from "../../ui/Select";
import { Textarea } from "../../ui/Textarea";

export type Confirmation = {
  source: string;
  revision: string;
  mode: NonNullable<WorktreeApplyInput["mode"]>;
  branch: string;
  message: string;
  name: string;
  email: string;
};

export function branchName(branch: string) {
  return branch.replace(/^refs\/heads\//, "");
}

const mergeNotices = {
  conflict: "三方合并有冲突。请检查冲突片段，或改选合入新分支、导出补丁。",
  dirty: "源工作区有未提交的改动。请整理后重新预览，或改选合入新分支、导出补丁。",
  unchanged: "当前分支已包含等效变更。可改选合入新分支或导出补丁。",
} as const;

type Props = {
  value: Confirmation;
  update: (value: Confirmation) => void;
  blocked?: string;
  busy: boolean;
  ready: boolean;
  merge?: WorktreeThreeWayPlan;
  error?: string;
};

export function WorktreeConfirmation({ value, update, blocked, busy, ready, merge, error }: Props) {
  const target = branchName(value.source);
  const modeHint = useId();
  const nameHint = useId();
  const threeWay = value.mode === "three_way";
  return <div className="worktree-confirmation">
    <label>{t("合入方式")}
      <Select value={value.mode} aria-describedby={modeHint} disabled={busy} onChange={event => {
        const mode = event.currentTarget.value;
        if (mode === "current" || mode === "new_branch" || mode === "three_way") update({ ...value, mode });
      }}>
        <option value="current" disabled={!!blocked}>{t("合入当前分支")}{blocked ? t("（受限）") : ""}</option>
        <option value="new_branch">{t("合入新分支")}{blocked ? t("（推荐）") : ""}</option>
        <option value="three_way">{t("尝试三方合并")}</option>
      </Select>
    </label>
    {value.mode === "new_branch" && <Input label={t("新分支名称")} required disabled={busy} value={value.branch}
      aria-describedby={nameHint} onChange={event => update({ ...value, branch: event.currentTarget.value })} />}
    <div id={modeHint} className={value.mode === "new_branch" ? "worktree-commit-message" : undefined}>
      {blocked && !threeWay && <p className="worktree-blocked">{blocked}</p>}
      {value.mode === "current" && !blocked && <p>{t("将审阅版本合回")} <code>{target}</code>{t("。")}</p>}
      {value.mode === "new_branch" && <p id={nameHint}>{t("新分支从审阅基线创建，源工作区保持原状。")}</p>}
      {threeWay && (error ? <p role="alert">{t("三方预览失败：{0} 请重新读取变更或改选其他方式。", error)}</p> :
        !merge ? <p role="status">{t("正在预览与")} <code>{target}</code> {t("的三方合并…")}</p> :
        merge.state === "ready" ? ready ? <p role="status">
          {merge.message && <span>{merge.message} </span>}{t("可合入")} <code>{target}</code>{t("，仍需确认。")}
        </p> : <p role="alert">{t("目标分支或合并版本不符，请重新读取变更。")}</p> :
        <p role="status" className="worktree-blocked">{merge.message || t(mergeNotices[merge.state])}</p>)}
      {blocked && threeWay && <Disclosure className="worktree-direct-reason" label={t("直接合回当前分支的限制")}>
        <p>{blocked}</p>
      </Disclosure>}
    </div>
    {(!threeWay || ready) && <>
      <Input label={t("提交作者")} required disabled={busy} value={value.name}
        onChange={event => update({ ...value, name: event.currentTarget.value })} />
      <Input label={t("作者邮箱")} type="email" required disabled={busy} value={value.email}
        onChange={event => update({ ...value, email: event.currentTarget.value })} />
      <Textarea className="worktree-commit-message" label={t("提交说明")} required disabled={busy} rows={2} autoGrow={false}
        value={value.message} onChange={event => update({ ...value, message: event.currentTarget.value })} />
    </>}
  </div>;
}
