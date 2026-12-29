import { t } from "../../i18n/tasks";
import { useState } from "react";
import { projectPath } from "../../api/client";
import type { Project, ProjectRepository, TaskInput } from "../../api/types";
import { useRead, type ApiRequest } from "./shared";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import "./task-dependency-field.css";

export type TaskProject = Pick<Project, "id" | "node_id" | "root_path"> & {
  revision?: number;
  defaultMemberID?: string;
};

export function useTaskRepositories(project: TaskProject | undefined, path: string, request: ApiRequest, draft: TaskInput) {
  const selected = draft.repository_ids ?? [];
  const base = project?.node_id && projectPath(project.id);
  const endpoint = base && path.startsWith(base + "/channels/") ? base + "/repositories" : undefined;
  const read = useRead<ProjectRepository[]>({ request, revision: project?.revision ?? 0 }, endpoint, "retain");
  const rows = read.data ?? [];
  const valid = Array.isArray(rows) && rows.every(repo => repo?.id && repo.project_id === project?.id &&
    repo.node_id === project.node_id && repo.primary === (repo.id === project.id)) &&
    new Set(rows.map(repo => repo.id)).size === rows.length;
  const repositories = valid ? rows : [];
  const error = read.error || (!valid || (!endpoint && selected.length) ? t("仓库列表与当前项目或节点不符。") : undefined);
  const missing = selected.filter(id => !repositories.some(repo => repo.id === id));
  const needsOwner = !!selected.length && !draft.assignee_member_id && !project?.defaultMemberID;
  const blocked = !!selected.length && (needsOwner || read.loading || !!error || !!missing.length);
  const primary = repositories.find(repo => repo.primary);
  const fallback = primary ? t("默认使用{0}", primary.name) : project?.root_path ? t("默认使用项目目录") : t("默认不使用仓库");
  return { selected, repositories, error, missing, needsOwner, blocked, loading: read.loading, retry: read.retry, fallback };
}

export function TaskRepositoryField({ choices, disabled, onChange }: {
  choices: ReturnType<typeof useTaskRepositories>;
  disabled: boolean;
  onChange: (ids?: string[]) => void;
}) {
  const { selected, repositories, error, missing, needsOwner, loading, retry, fallback } = choices;
  const [open, setOpen] = useState(!!selected.length);
  if (!error && !selected.length && !repositories.some(repo => !repo.primary)) return null;
  const summary = selected.length ? selected.map(id => repositories.find(repo => repo.id === id)?.name || id).join(t("、")) : fallback;
  function remove(id: string) {
    const remaining = selected.filter(item => item !== id);
    onChange(remaining.length ? remaining : undefined);
  }
  return <div className="task-repository-field">
    <Disclosure variant="plain" className="task-dependency-field" open={open} onOpenChange={setOpen}
      label={<><span>{t("工作仓库")}</span><small>{summary}</small></>}>
      {open && !!repositories.length && <fieldset aria-label={t("工作仓库")} className="dependency-choices" disabled={disabled}>
        <small>{t("勾选后仅使用所选仓库，每仓有独立工作树。先选的仓库是起始目录。")}</small>
        <div className="dependency-options">
          {repositories.map(repo => {
            const index = selected.indexOf(repo.id);
            return <label key={repo.id} className="ops-check">
              <input type="checkbox" checked={index >= 0} aria-label={repo.name} aria-description={repo.root_path}
                disabled={index < 0 && (loading || !!error)}
                onChange={() => index >= 0 ? remove(repo.id) : onChange([...selected, repo.id])} />
              <span>{repo.name}{repo.primary && <small> {t("· 主仓库")}</small>}</span>
              {index >= 0 && <small>{index === 0 ? t("起始目录") : t("第 {0} 项", index + 1)}</small>}
              <code>{repo.root_path}</code>
            </label>;
          })}
        </div>
      </fieldset>}
    </Disclosure>
    {loading && <small role="status">{t("正在核对仓库…")}</small>}
    {error && <AlertBanner size="sm" variant="danger" title={t("仓库读取失败，{0}", error)}
      action={{ label: t("重新读取仓库"), onClick: retry, disabled: loading }} />}
    {!loading && missing.map(id => <Button key={id} type="button" variant="link" disabled={disabled} onClick={() => remove(id)}>
      {t("移除不可用的仓库 {0}", id)}
    </Button>)}
    {needsOwner && <small role="alert">{t("频道未设置默认接话人，请先选择负责人。")}</small>}
  </div>;
}
