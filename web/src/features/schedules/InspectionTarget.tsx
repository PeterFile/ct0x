import { useReducer, useState } from "react";
import { budgetsPath, type BudgetReport } from "../../api/budgets";
import { request } from "../../api/client";
import { validId } from "../../api/directChats";
import type { ScheduleTarget } from "../../api/schedules";
import { grantsPath, sameInspectionTarget, type InspectionGrant } from "../../api/suggestions";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { timestamp } from "../../ui/format";
import { useRead } from "../operations/shared";
import { Budget } from "../suggestions/Inspections";
import type { ScheduleChoices } from "./ScheduleEditor";

function useInspectionAccess(active: boolean, revision: number) {
  const context = { request, revision };
  const grants = useRead<InspectionGrant[]>(context, active ? grantsPath : "", "retain");
  const budget = useRead<BudgetReport>(context, active ? budgetsPath : "", "retain");
  return {
    grants: grants.data, budget: budget.data, loading: grants.loading || budget.loading,
    error: grants.error ? "巡检授权读取失败。" + grants.error : budget.error && "预算读取失败。" + budget.error,
  };
}

function Scope({ grant, budget }: { grant: InspectionGrant; budget?: BudgetReport }) {
  return <div className="schedule-inspection">
    <p>授权于 {timestamp(grant.created_at)}。每次只读检查项目任务、失败记录和代码中的 TODO、FIXME，可能产生模型费用。采纳前不会改文件、发消息或创建任务。</p>
    <Budget target={grant} report={budget} />
  </div>;
}

export function useInspectionTarget(active: boolean, choices: ScheduleChoices, initial?: InspectionGrant) {
  const [selected, select] = useState(initial);
  const [revision, refresh] = useReducer(n => n + 1, 0);
  const access = useInspectionAccess(active, revision);
  const dirty = selected?.id !== initial?.id;
  if (!active) return { dirty };

  const options = access.grants?.flatMap(grant => {
    if (grant.revoked_at || !validId(grant.id) || !validId(grant.member_id) || !validId(grant.channel_id) ||
        !validId(grant.bot_id) || !validId(grant.project_id) || !grant.model || !grant.provider_id) return [];
    const project = choices.projects?.find(item => item.id === grant.project_id && !item.archived_at);
    const bot = choices.bots?.find(item => item.id === grant.bot_id && item.workspace_id === project?.workspace_id);
    return project && bot ? [{ grant, label: project.name + " · " + bot.name }] : [];
  });
  const current = selected && options?.find(({ grant }) => grant.id === selected.id && sameInspectionTarget(selected, grant));
  const grant = current?.grant;
  const loading = access.loading || !choices.projects || !choices.bots;
  const error = access.error || choices.projectError || choices.botError;
  const target: ScheduleTarget | undefined = !error && !loading && grant && !grant.unavailable && access.budget ?
    { kind: "inspection", project_id: grant.project_id, bot_id: grant.bot_id, grant_id: grant.id } : undefined;
  const projectField = <label>巡检授权<Select disabled={!!error || loading} title={current?.label} value={grant?.id ?? ""}
    onChange={event => select(options?.find(item => item.grant.id === event.target.value)?.grant)}>
    <option value="">选择项目和 Bot</option>
    {options?.map(({ grant, label }) => <option key={grant.id} value={grant.id} disabled={!!grant.unavailable}>
      {label}{grant.unavailable && "（" + grant.unavailable + "）"}
    </option>)}
  </Select></label>;
  const fields = <div className="schedule-inspection">
    {error ? <p role="alert">{error}</p> :
      loading ? <p role="status">正在读取巡检授权和预算…</p> :
      selected && !grant ? <p role="alert">原巡检授权已失效，请重新选择授权。</p> :
      grant?.unavailable ? <p role="alert">{grant.unavailable}</p> :
      !options?.some(item => !item.grant.unavailable) ? <p role="status">暂无可用授权。请在「主动建议」的「巡检与授权」中确认项目和 Bot。</p> : null}
    {grant && <Scope grant={grant} budget={access.budget} />}
    <Button variant="link" size="sm" onClick={() => { refresh(); choices.refresh(); }}>刷新巡检授权和预算</Button>
  </div>;
  return { dirty, target, projectField, fields };
}

export function usePlannedInspection(target: ScheduleTarget, revision: number) {
  const { grants, budget, loading, error } = useInspectionAccess(target.kind === "inspection", revision);
  if (target.kind !== "inspection") return { blocked: false };
  const grant = grants?.find(item => item.id === target.grant_id && item.project_id === target.project_id &&
    item.bot_id === target.bot_id && !item.revoked_at);
  const blocked = loading || !!error || !budget || !grant || !!grant.unavailable;
  const details = <>
    {grant && <Scope grant={grant} budget={budget} />}
    {error ? <p role="alert">{error}请刷新计划。</p> :
      loading && !grant ? <p role="status">正在核对巡检授权…</p> :
      !grant ? <p className="schedule-warning">原巡检授权已失效。若要继续巡检，请在「主动建议」中确认授权后新建计划。</p> :
      grant.unavailable && <p className="schedule-warning">{grant.unavailable}</p>}
  </>;
  return { blocked, details };
}
