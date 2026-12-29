import { t } from "../../i18n/workspace";
import { useLayoutEffect, useReducer, useState } from "react";
import { projectPath } from "../../api/client";
import { validBranchWorktree, validId, validRepositoryName } from "../../api/directChats";
import { useQuery } from "../../api/queries";
import type { BranchWorktree, Project, ProjectRepository, ProviderStatus } from "../../api/types";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { Switch } from "../../ui/Switch";

type Choice = { id?: string; revision: number; expired?: boolean };

export function worktreeUnavailable(agent?: ProviderStatus) {
  const caps = agent?.capabilities;
  if (!agent || agent.install === "missing" || agent.install === "incompatible") return t("当前 Agent 不可用，请更换 Agent。");
  if (caps?.workspace !== true) return t("当前 Agent 不支持工作区，请更换 Agent。");
  if (caps.gated_launch !== true || agent.boundary_enforcement !== "os_sandbox" ||
      !(caps.direct === true && caps.ordinary_kernel === false || caps.direct === false && caps.ordinary_kernel === true)) {
    return t("当前 Agent 无法确认私聊沙箱隔离，请更换 Agent。");
  }
  return "";
}

function validRepositories(items: ProjectRepository[] | undefined, project: Project) {
  return Array.isArray(items) && items.every(repo => validId(repo?.id) && repo.project_id === project.id &&
    repo.node_id === project.node_id && repo.primary === (repo.id === project.id) && validRepositoryName(repo.name)) &&
    new Set(items.map(item => item.id)).size === items.length;
}

export function useBranchWorktree(project: Project | undefined, unavailable: string, revision: number) {
  const [choice, setChoice] = useState<Choice>();
  const [retry, reload] = useReducer(value => value + 1, 0);
  const catalogVersion = revision + retry;
  const [previewVersion, refresh] = useReducer(value => value + 1, 0);
  const enabled = !!choice;
  const expired = enabled && (choice.expired || choice.revision !== revision);
  const path = enabled && project && !unavailable ? projectPath(project.id) + "/repositories" : "";
  const catalog = useQuery<ProjectRepository[]>(path, catalogVersion);
  const listed = !!path && "revision" in catalog && catalog.revision === catalogVersion;
  const repositories = listed && !catalog.error && project && validRepositories(catalog.data, project) ? catalog.data : undefined;
  const selected = choice?.id ? repositories?.find(repo => repo.id === choice.id) : repositories?.[0];
  const endpoint = selected && !expired ? path + "/" + encodeURIComponent(selected.id) + "/branch-base" : "";
  const response = useQuery<unknown>(endpoint, previewVersion);
  const ready = !!endpoint && "revision" in response && response.revision === previewVersion;
  const base = ready && !response.error && validBranchWorktree(response.data) && response.data.repository_id === selected?.id &&
    response.data.repository_name === selected.name ? response.data : undefined;

  useLayoutEffect(() => {
    if (selected && choice && !choice.id) setChoice({ ...choice, id: selected.id });
  }, [selected, choice]);

  function check(id?: string) {
    setChoice({ id, revision });
    reload();
    refresh();
  }

  function choose(id: string) {
    setChoice({ id, revision });
    refresh();
  }

  function expire() {
    if (choice) setChoice({ ...choice, expired: true });
  }

  const error = !listed ? "" : catalog.error ? t("无法读取仓库，{0}", catalog.error) :
    !repositories ? t("仓库列表与当前项目或节点不符。") :
    !repositories.length ? t("项目没有可用的 Git 仓库。") :
    !selected ? t("原仓库已不可用，请重新选择。") :
    expired ? t("原基准已失效。") :
    !ready ? "" : response.error ? t("基准读取失败，{0}", response.error) :
    !base ? t("基准与所选仓库不符。") : "";
  return { enabled, unavailable, repositories, selected, base, error, listed, expire, choose,
    toggle: (on: boolean) => on ? check() : setChoice(undefined), retry: () => check(choice?.id) };
}

export function BranchBase({ base }: { base: BranchWorktree }) {
  return <div className="branch-base">
    <span>{base.repository_name}</span>
    <code aria-label={t("基准提交")}>{base.base_commit}</code>
  </div>;
}

export function BranchWorktreeField({ state, disabled, onChange, reload }: {
  state: ReturnType<typeof useBranchWorktree>; disabled: boolean; onChange: () => void; reload?: () => void;
}) {
  const { enabled, unavailable, repositories, selected, error, listed, base } = state;
  return <div className="branch-worktree">
    <Switch side="left" label={t("独立代码工作树")} checked={enabled} disabled={disabled || !enabled && !!unavailable}
      onCheckedChange={on => { onChange(); state.toggle(on); }} />
    {unavailable ? <small role="status">{unavailable} {reload &&
      <Button type="button" variant="link" disabled={disabled} onClick={reload}>{t("重新读取")}</Button>}</small> : enabled && <>
      <small>{t("代码从所选仓库当前提交开始，与消息时间无关。不带入未提交的修改和草稿，不会自动合回。")}</small>
      {!!repositories?.length && <label className="ws-field">
        <span className="ws-field-label">{t("代码仓库")}</span>
        <Select aria-label={t("代码仓库")} value={selected?.id ?? ""} disabled={disabled}
          onChange={event => { onChange(); state.choose(event.target.value); }}>
          {!selected && <option value="" disabled>{t("请选择仓库")}</option>}
          {repositories.map(repo => <option key={repo.id} value={repo.id}>{repo.name}{repo.primary && t(" · 主仓库")}</option>)}
        </Select>
      </label>}
      {error ? <small role="alert">{error} <Button type="button" variant="link" disabled={disabled}
        onClick={() => { onChange(); state.retry(); }}>{t("重新核对基准")}</Button></small> :
        base ? <div aria-live="polite"><small>{t("基准提交")}</small><BranchBase base={base} /></div> :
        <small role="status">{listed ? t("正在读取基准提交…") : t("正在读取代码仓库…")}</small>}
    </>}
  </div>;
}
