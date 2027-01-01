import { t } from "../../i18n/schedules";
import { errorMessage } from "../../i18n/remote";
import { useState } from "react";
import { budgetsPath, type BudgetReport } from "../../api/budgets";
import { channelPath, query, request } from "../../api/client";
import { useCatalog } from "../../api/queries";
import {
  grantsPath, inspectionsPath, inspectionTarget, type Inspection, type InspectionGrant, type InspectionTarget, type Suggestion,
} from "../../api/suggestions";
import type { Channel, Member, Project } from "../../api/types";
import { Disclosure } from "../../ui/Accordion";
import { AlertBanner } from "../../ui/Alert";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { Data } from "../../ui/ReadState";
import { Select } from "../../ui/Select";
import { exactTokens, formatTokens, timestamp, tokenHint } from "../../ui/format";
import { usePage, useRead, type useWrite } from "../operations/shared";
import { ProviderIcon } from "../operations/ProviderIcon";
import { scopes } from "../usage/BudgetEditors";
import { money } from "../usage/costs";

type Props = {
  project: Project;
  onSchedule?: (grant: InspectionGrant) => void;
  channels?: Channel[];
  reconfirm?: Pick<Suggestion, "bot_id" | "grant_id">;
  botName: (id: string) => string;
  revision: number;
  write: ReturnType<typeof useWrite>;
};

export function Budget({ target, report }: { target: InspectionTarget; report?: BudgetReport }) {
  const limits = report?.limits.filter(item => item.scope === "workspace" ||
    item.scope === "project" && item.target_id === target.project_id ||
    item.scope === "member" && item.target_id === target.member_id);
  const subscription = report?.selections?.find(row => row.member_id === target.member_id && row.provider_id === target.provider_id)
    ?.options.some(model => model.model === target.model && model.subscription);
  const rate = report?.rates.find(row => row.provider_id === target.provider_id && row.model === target.model);
  return <div className="suggestion-cost">
    <p className="suggestion-model">
      <span>{t("巡检模型")}</span>
      <span className="suggestion-provider">
        <ProviderIcon identity={`agent:${target.provider_id}`} fallback="providers" />
        <span>{target.provider_id}</span>
        <strong>{target.model}</strong>
      </span>
    </p>
    {report && <>
      {subscription ? <p>{t("使用订阅额度，巡检前会核对可用额度。")}</p> :
        rate ? <p>{t("每百万 Token 输入 {0}，输出 {1}", money(rate.input_usd_per_million), money(rate.output_usd_per_million))}</p> :
        <p>{t("未设置此模型的按量单价。")}</p>}
      {limits?.length ? limits.map(limit => <p key={limit.scope}>
        {t("{0} 剩余 {1} / {2}", scopes[limit.scope], money(limit.remaining_usd), money(limit.limit_usd))}
      </p>) : <p>{t("暂无适用预算，请在用量分析中设置。")}</p>}
    </>}
  </div>;
}

function GrantForm({ project, channels, grants, report, revision, write, disabled, reconfirm }: Omit<Props, "botName"> & {
  grants: InspectionGrant[];
  report?: BudgetReport;
  disabled: boolean;
}) {
  const [channelId, setChannelId] = useState("");
  const [memberId, setMemberId] = useState("");
  const available = channels?.filter(item => item.project_id === project.id && !item.archived_at);
  const channel = available?.find(item => item.id === channelId);
  const path = channel && channelPath({ project_id: project.id, channel_id: channel.id });
  const members = useCatalog<Member>(path ? path + "/members" : "", revision);
  const choices = members.data?.filter(item => item.status === "active" && !!item.bot_id && !item.task_id &&
    item.project_id === project.id && item.channel_id === channel?.id && (!reconfirm || item.bot_id === reconfirm.bot_id));
  const member = choices?.find(item => item.id === memberId);
  const existing = member && grants.find(item => item.bot_id === member.bot_id);
  const target: InspectionTarget | undefined = member?.bot_id && member.provider_id && member.model ? {
    project_id: project.id, channel_id: member.channel_id, member_id: member.id,
    bot_id: member.bot_id, provider_id: member.provider_id, model: member.model,
  } : undefined;

  async function authorize() {
    if (!target || existing) return;
    const result = await write.send<InspectionGrant>(grantsPath, "POST", target, {
      target: member?.name || target.bot_id, action: t("授权只读巡检"), receipt: t("已授权此项目只读巡检。"),
    });
    if (result) setMemberId("");
  }

  return <section className="suggestion-row" aria-label={t("新增授权")}>
    <h3>{t("授权只读巡检")}</h3>
    <p>{t("仅允许所选 Bot 用指定模型审阅「{0}」的任务、失败记录和代码中的 TODO、FIXME。巡检可能产生费用。采纳前不会改文件、发消息或创建任务。", project.name)}</p>
    <div className="suggestion-fields">
      <label>{t("接收任务的频道")}<Select value={channel?.id ?? ""} disabled={write.busy || !available?.length}
        onChange={event => { setChannelId(event.target.value); setMemberId(""); }}>
        <option value="">{t("选择频道")}</option>
        {available?.map(item => <option key={item.id} value={item.id}>#{item.name}</option>)}
      </Select></label>
      <label>{t("提出并执行建议的 Bot")}<Select value={member?.id ?? ""} disabled={write.busy || !choices?.length}
        onChange={event => setMemberId(event.target.value)}>
        <option value="">{t("选择 Bot")}</option>
        {choices?.map(item => <option key={item.id} value={item.id}>{item.name || item.bot_id}</option>)}
      </Select></label>
    </div>
    {available && !available.length && <p>{t("此项目没有可用频道，请先创建或恢复频道。")}</p>}
    {members.error && <AlertBanner size="sm" variant="danger" title={t("成员读取失败。{0}", members.error)} />}
    {channel && !members.data && !members.error && <p role="status">{t("正在读取频道成员…")}</p>}
    {channel && choices && !choices.length && <p>{reconfirm ?
      t("此频道没有原 Bot，请更换频道或点击频道顶部的头像组添加原 Bot。") : t("请先点击频道顶部的头像组添加 Bot。")}</p>}
    {member && !target && <p>{t("请点击频道顶部的头像组，为此 Bot 指定具体模型。")}</p>}
    {target && <Budget target={target} report={report} />}
    {existing && <p>{t("此 Bot 已获本项目的巡检授权。如需更换频道或模型，请先撤销原授权。")}</p>}
    <div className="suggestion-line suggestion-actions">
      <Button size="sm" disabled={disabled || !target || !!existing || !!members.error || members.revision !== revision}
        onClick={() => void authorize()}>{t("授权此项目只读巡检")}</Button>
    </div>
  </section>;
}

const runStates = { succeeded: "已完成", failed: "失败", running: "巡检中" } as const;

function Charge({ run }: { run: Inspection }) {
  if (run.pending_charge) return <>{t("费用待核对，预留 {0}", money(run.reserved_usd))}</>;
  if (run.actual_usd != null) return <>{t("实际费用 {0}", money(run.actual_usd))}</>;
  if (run.estimated_usd != null) return <>{t("估算费用 {0}", money(run.estimated_usd))}</>;
  if (run.state === "running") return <>{t("已预留 {0}", money(run.reserved_usd))}</>;
  return <>{t("暂无费用记录")}</>;
}

export function InspectionSummary({ run, bot }: { run: Inspection; bot: string }) {
  return <article className="suggestion-row">
    <header className="suggestion-line">
      <span className="suggestion-line"><strong>{bot}</strong>{t(runStates[run.state])}</span>{timestamp(run.started_at)}
    </header>
    <p>{t("发现 {0} 项，新增 {1} 项。检查 {2} 条线索、{3} 个文件。", run.found, run.added, run.source_count, run.files_read)}</p>
    {run.partial && <p className="suggestion-warning">{t("仅检查了部分内容。")}</p>}
    {run.error && <p role="alert">{errorMessage(run.error)}</p>}
    <p className="suggestion-line suggestion-cost">
      <span>{run.provider_id}</span><span>{run.model}</span><span><Charge run={run} /></span>
      {run.usage && <span {...tokenHint([run.usage.input_tokens, run.usage.output_tokens],
        t("输入 {0}、输出 {1} Token", exactTokens(run.usage.input_tokens), exactTokens(run.usage.output_tokens)))}>
        {t("输入 {0}、输出 {1} Token", formatTokens(run.usage.input_tokens), formatTokens(run.usage.output_tokens))}
      </span>}
    </p>
  </article>;
}

function History({ project, botName, revision }: Pick<Props, "project" | "botName" | "revision">) {
  const page = usePage<Inspection>({ request, revision, members: [] },
    query(inspectionsPath, { project_id: project.id, limit: 10 }), undefined, false, t("下一页"), t("回到第一页"), t("巡检分页"));
  return <section aria-label={t("巡检记录")}>
    <h3>{t("巡检记录")}</h3>
    <Data {...page} label={t("巡检记录")} empty={
      <EmptyState compact align="center" variant="no-results" announce={false} title={t("暂无巡检记录")} />}>
      {page.data?.items.some(run => run.project_id !== project.id) ? <p role="alert">{t("收到其他项目的巡检记录，请刷新后再试。")}</p> :
        page.data?.items.map(run => <InspectionSummary key={run.id} run={run} bot={botName(run.bot_id)} />)}
    </Data>
    {page.controls}
  </section>;
}

export function Inspections({ project, channels, botName, revision, write, reconfirm, onSchedule }: Props) {
  const [failed, setFailed] = useState<Inspection>();
  const context = { request, revision };
  const grants = useRead<InspectionGrant[]>(context, grantsPath, "retain");
  const budget = useRead<BudgetReport>(context, budgetsPath, "retain");
  const current = grants.data?.filter(item => item.project_id === project.id && !item.revoked_at &&
    (!reconfirm || item.bot_id === reconfirm.bot_id));
  const disabled = write.busy || grants.loading || !!grants.error;
  const form = !project.archived_at && current && (!reconfirm || !current.length) &&
    <GrantForm project={project} channels={channels} disabled={disabled} reconfirm={reconfirm}
      grants={current} report={budget.data} revision={revision} write={write} />;

  async function inspect(grant: InspectionGrant) {
    setFailed(undefined);
    const run = await write.send<Inspection>(grantsPath + "/" + encodeURIComponent(grant.id) + "/inspect", "POST", {}, {
      target: botName(grant.bot_id), action: t("正在巡检"),
      receipt: result => result.state === "failed" ? "" : result.state === "running" ?
        t("巡检仍在进行，请刷新查看。") : t("巡检完成，新增 {0} 项建议。", result.added),
      inspectionTarget: inspectionTarget(grant),
    });
    if (run?.state === "failed") setFailed(run);
  }

  async function revoke(grant: InspectionGrant) {
    await write.send<InspectionGrant>(grantsPath + "/" + encodeURIComponent(grant.id), "DELETE", undefined, {
      target: botName(grant.bot_id), action: t("撤销授权"), receipt: t("已撤销此项目的巡检授权。"),
      inspectionTarget: inspectionTarget(grant),
    });
  }

  return <>
    {reconfirm && <section className="suggestion-row" aria-label={t("重新确认原 Bot")}>
      <h3>{t("重新确认「{0}」", botName(reconfirm.bot_id))}</h3>
      <p>{t("此建议由「{0}」最先提出。请在「{1}」中重新授权该 Bot，再手动巡检。只有再次发现同一问题后，才能返回建议采纳。", botName(reconfirm.bot_id), project.name)}</p>
      {current?.some(grant => grant.id === reconfirm.grant_id) && <p>{t("请先撤销旧授权，再选择原 Bot 所在的频道和模型。")}</p>}
    </section>}
    {budget.error && <AlertBanner size="sm" variant="danger" title={t("预算读取失败。{0}", budget.error)} />}
    {budget.loading && <p role="status">{t("正在读取预算…")}</p>}
    <Data {...grants} label={t("巡检授权")}>
      {!!current?.length && <section aria-label={t("已授权的 Bot")}>
        <h3>{t("已授权的 Bot")}</h3>
        {current.map(grant => <article className="suggestion-row" key={grant.id} aria-label={botName(grant.bot_id)}>
          <header className="suggestion-line">
            <strong>{botName(grant.bot_id)} · #{channels?.find(item => item.id === grant.channel_id)?.name || grant.channel_id}</strong>
            <span>{t("授权于")} {timestamp(grant.created_at)}</span>
          </header>
          <Budget target={grant} report={budget.data} />
          {failed?.grant_id === grant.id && <p role="alert">{t("巡检失败。{0}", failed.error ? errorMessage(failed.error) : t("请核对巡检记录。"))}</p>}
          {grant.unavailable && <p className="suggestion-warning">{grant.unavailable}</p>}
          <div className="suggestion-line suggestion-actions">
            <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void revoke(grant)}>{t("撤销授权")}</Button>
            {onSchedule && !reconfirm && !project.archived_at && !grant.unavailable &&
              <Button size="sm" variant="secondary" disabled={disabled || budget.loading || !!budget.error}
                onClick={() => onSchedule(grant)}>{t("安排巡检")}</Button>}
            <Button size="sm" disabled={disabled || !!project.archived_at || !!grant.unavailable ||
              grant.id === reconfirm?.grant_id || budget.loading || !!budget.error}
              onClick={() => void inspect(grant)}>{t("立即巡检")}</Button>
          </div>
        </article>)}
        <p className="suggestion-note">{t("巡检可能产生模型费用。撤销授权会暂停关联的定时巡检，此授权下的建议将不能再采纳。")}</p>
      </section>}
      {form && current?.length ? <Disclosure key={current.length} variant="plain" label={t("授权其他 Bot")}>{form}</Disclosure> : form}
    </Data>
    {!reconfirm && <History project={project} botName={botName} revision={revision} />}
  </>;
}
