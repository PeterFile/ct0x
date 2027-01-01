import { useState } from "react";
import { totalTokens, type UsageSummaryReport } from "../../api/usage";
import { t } from "../../i18n/accounts";
import { Chart } from "../../ui/Chart";
import { exactTokens, formatTokens } from "../../ui/format";

export function UsageTrend({ days }: Pick<UsageSummaryReport, "days">) {
  const [preview, setPreview] = useState<string>();
  if (!days?.length) return null;
  const data = days.map(day => {
    const value = totalTokens(day);
    const prefix = day.incomplete ? "≥ " : "";
    const missing = !!day.incomplete && value === 0;
    const reading = missing ? t("暂不可用") : prefix + exactTokens(value) + " Token";
    return { value, missing, prefix, reading, caption: day.date, label: day.date + t("，") + reading };
  });
  const known = data.filter(day => !day.missing).length;
  if (!known) return <p role="status">{t("每日用量暂不可用。")}</p>;
  const peak = data.reduce((best, day, i) => !day.missing && (best < 0 || day.value > data[best].value) ? i : best, -1);
  const index = data.findIndex(day => day.caption === preview);
  const active = index < 0 && data[peak].value > 0 ? peak : index;
  const first = data[0].caption;
  const last = data[data.length - 1].caption;
  const incomplete = (Date.parse(last) - Date.parse(first)) / 86_400_000 + 1 > known;
  const amount = index < 0 ? data[peak].prefix + formatTokens(data[peak].value) + " Token" : data[index].reading;
  return <Chart aria-label={t("每日用量")} className="usage-trend" variant="bars" label={<h3>{t("每日用量")}</h3>}
    value={amount} description={<>
      {active < 0 ? <span>{incomplete ? t("已报告日期无用量") : t("这段时间没有用量")}</span> :
        <span>{index < 0 ? t("峰值 ") : t("预览 ")}{data[active].caption}</span>}
      {incomplete && <small>{t("仅含 {0} 天记录", known)}</small>}
    </>}
    startLabel={first} endLabel={first === last ? "" : last}
    format={value => formatTokens(value, 1)}
    data={data}
    selection={{
      active,
      preview: i => setPreview(i === undefined ? undefined : data[i].caption),
      select: i => setPreview(data[i].caption),
    }}
  />;
}
