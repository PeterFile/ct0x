import { useId, useState, type Ref } from "react";
import { Icon } from "../../Icon";
import type { ExecutionReceipt, SkillSnapshot, Usage } from "../../api/types";
import { RecordText } from "./CollaborationRecord";
import { Facts } from "../../ui/RecordDisplay";
import "./run-usage.css";

const percent = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 });
const counts = new Intl.NumberFormat("zh-CN");

function value(count: number) {
  return Number.isSafeInteger(count) && count >= 0 ? counts.format(count) : "未知";
}

function rate({ input_tokens: input, cache_read_tokens: read }: Usage) {
  if (!Number.isSafeInteger(input)) return "未知";
  if (input <= 0) return "无输入 Token";
  return Number.isSafeInteger(read) && read >= 0 && read <= input ? percent.format(read / input) : "未知";
}

const metrics: [string, (usage: Usage) => string][] = [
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
  return <>
    <div className="run-usage">
      <div className="run-usage-title">
        <h3 ref={heading} tabIndex={-1} id={title}>本轮用量</h3>
        {first && total && <button type="button" className="button-link" aria-controls={table}
          aria-expanded={expanded} onClick={() => setExpanded(open => !open)}>
          首次调用<Icon name="down" size={14} />
        </button>}
        {!first && <span>首次调用未提供</span>}
      </div>
      {!total && <p className="muted">回执未提供累计用量。</p>}
      {(total || comparison) && <div className="run-usage-scroll">
        <table id={table} aria-labelledby={title}>
          <thead><tr><th scope="col">指标</th>
            {total && <th scope="col">累计</th>}
            {comparison && <th scope="col">首次调用</th>}
          </tr></thead>
          <tbody>{metrics.map(([label, display]) => <tr key={label}>
            <th scope="row">{label}</th>
            {total && <td>{display(total)}</td>}
            {comparison && <td>{display(comparison)}</td>}
          </tr>)}</tbody>
        </table>
      </div>}
    </div>
    <details className="run-skills"><summary>本轮技能快照</summary>
      {run.skills?.length ? run.skills.map(skill => <article key={skill.id}>
        <h4>{skill.name}</h4>
        {skill.description && <RecordText text={skill.description} />}
        <Facts rows={[
          ["快照 ID", <code>{skill.id}</code>], ["SHA-256", <code>{skill.content_sha256}</code>],
          ["来源", skill.source_uri && <code>{skill.source_uri}</code>],
        ]} />
      </article>) : <p className="muted">没有已记录的技能快照。</p>}
    </details>
  </>;
}
