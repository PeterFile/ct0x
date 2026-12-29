import { t } from "../../i18n/ops";
import { byLocale } from "../../i18n";
import { useId, useState, type Ref } from "react";
import { Icon } from "../../Icon";
import type { ExecutionReceipt, SkillSnapshot, Usage } from "../../api/types";
import { RecordText } from "./CollaborationRecord";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { DataTable, type DataTableColumn } from "../../ui/DataTable";
import { Facts } from "../../ui/RecordDisplay";
import "./run-usage.css";

const percent = byLocale(locale => new Intl.NumberFormat(locale, { style: "percent", maximumFractionDigits: 1 }));
const counts = byLocale(locale => new Intl.NumberFormat(locale));

function value(count: number) {
  return Number.isSafeInteger(count) && count >= 0 ? counts().format(count) : t("未知");
}

function rate({ input_tokens: input, cache_read_tokens: read }: Usage) {
  if (!Number.isSafeInteger(input)) return t("未知");
  if (input <= 0) return t("无输入 Token");
  return Number.isSafeInteger(read) && read >= 0 && read <= input ? percent().format(read / input) : t("未知");
}

type Metric = [Parameters<typeof t>[0], (usage: Usage) => string];

const metrics: Metric[] = [
  ["输入 Token", usage => value(usage.input_tokens)],
  ["缓存读取 Token", usage => value(usage.cache_read_tokens)],
  ["缓存命中率", rate],
  ["输出 Token", usage => value(usage.output_tokens)],
];

type RunRecord = {
  receipt?: Pick<ExecutionReceipt, "usage" | "first_call_usage">;
  skills?: Pick<SkillSnapshot, "id" | "name" | "description" | "content_sha256" | "source_uri">[];
};

export function RunUsage({ run, heading }: { run: RunRecord; heading?: Ref<HTMLHeadingElement> }) {
  const [expanded, setExpanded] = useState(false);
  const title = useId();
  const table = useId();
  const total = run.receipt?.usage;
  const first = run.receipt?.first_call_usage;
  const comparison = first && (!total || expanded) ? first : undefined;
  const columns: DataTableColumn<Metric>[] = [
    { key: "metric", header: t("指标"), rowHeader: true, cell: ([label]) => t(label) },
  ];
  if (total) columns.push({ key: "total", header: t("累计"), align: "right", cell: ([, display]) => display(total) });
  if (comparison) columns.push({ key: "first", header: t("首次调用"), align: "right", cell: ([, display]) => display(comparison) });
  return <>
    <div className="run-usage">
      <div className="run-usage-title">
        <h3 ref={heading} tabIndex={-1} id={title}>{t("本轮用量")}</h3>
        {first && total && <Button type="button" variant="link" aria-controls={table}
          aria-expanded={expanded} onClick={() => setExpanded(open => !open)}>
          {t("首次调用")}<Icon name="down" size={14} />
        </Button>}
        {!first && <span>{t("首次调用未提供")}</span>}
      </div>
      {!total && <p className="muted">{t("回执未提供累计用量。")}</p>}
      {(total || comparison) && <DataTable id={table} aria-labelledby={title} rows={metrics}
        columns={columns} rowKey={([label]) => label} />}
    </div>
    <Disclosure className="run-skills" label={t("本轮技能快照")}>
      {run.skills?.length ? run.skills.map(skill => <article key={skill.id}>
        <h4>{skill.name}</h4>
        {skill.description && <RecordText text={skill.description} />}
        <Facts rows={[
          [t("快照 ID"), <code>{skill.id}</code>], ["SHA-256", <code>{skill.content_sha256}</code>],
          [t("来源"), skill.source_uri && <code>{skill.source_uri}</code>],
        ]} />
      </article>) : <EmptyState compact announce={false} variant="no-results" title={t("没有已记录的技能快照。")} />}
    </Disclosure>
  </>;
}
