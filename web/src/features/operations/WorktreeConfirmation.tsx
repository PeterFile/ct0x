import { useId } from "react";
import type { WorktreeApplyInput, WorktreeThreeWayPlan } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { Select } from "../../ui/Select";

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
};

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
    <label>合入方式
      <Select value={value.mode} aria-describedby={modeHint} disabled={busy} onChange={event => {
        const mode = event.currentTarget.value;
        if (mode === "current" || mode === "new_branch" || mode === "three_way") update({ ...value, mode });
      }}>
        <option value="current" disabled={!!blocked}>合入当前分支{blocked ? "（受限）" : ""}</option>
        <option value="new_branch">合入新分支{blocked ? "（推荐）" : ""}</option>
        <option value="three_way">尝试三方合并</option>
      </Select>
    </label>
    {value.mode === "new_branch" && <label><span>新分支名称</span>
      <input required disabled={busy} value={value.branch} aria-describedby={nameHint}
        onChange={event => update({ ...value, branch: event.currentTarget.value })} />
    </label>}
    <div id={modeHint} className={value.mode === "new_branch" ? "worktree-commit-message" : undefined}>
      {blocked && !threeWay && <p className="worktree-blocked">{blocked}</p>}
      {value.mode === "current" && !blocked && <p>将审阅版本合回 <code>{target}</code>。</p>}
      {value.mode === "new_branch" && <p id={nameHint}>新分支从审阅基线创建，源工作区保持原状。</p>}
      {threeWay && (error ? <p role="alert">三方预览失败：{error} 请重新读取变更或改选其他方式。</p> :
        !merge ? <p role="status">正在预览与 <code>{target}</code> 的三方合并…</p> :
        merge.state === "ready" ? ready ? <p role="status">
          {merge.message && <span>{merge.message} </span>}可合入 <code>{target}</code>，仍需确认。
        </p> : <p role="alert">目标分支或合并版本不符，请重新读取变更。</p> :
        <p role="status" className="worktree-blocked">{merge.message || mergeNotices[merge.state]}</p>)}
      {blocked && threeWay && <Disclosure className="worktree-direct-reason" label="直接合回当前分支的限制">
        <p>{blocked}</p>
      </Disclosure>}
    </div>
    {(!threeWay || ready) && <>
      <label><span>提交作者</span>
        <input required disabled={busy} value={value.name} onChange={event => update({ ...value, name: event.currentTarget.value })} />
      </label>
      <label><span>作者邮箱</span>
        <input type="email" required disabled={busy} value={value.email} onChange={event => update({ ...value, email: event.currentTarget.value })} />
      </label>
      <label className="worktree-commit-message"><span>提交说明</span>
        <textarea required disabled={busy} rows={2} value={value.message}
          onChange={event => update({ ...value, message: event.currentTarget.value })} />
      </label>
    </>}
  </div>;
}
