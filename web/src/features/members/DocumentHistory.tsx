import { t } from "../../i18n/members";
import { useMemo, useReducer, useState } from "react";
import { documentPath, validVersions, type BotDocument } from "../../api/botDocuments";
import { query } from "../../api/client";
import { useQuery } from "../../api/queries";
import type { Page } from "../../api/types";
import { AlertBanner } from "../../ui/Alert";
import { EmptyState } from "../../ui/EmptyState";
import { Button } from "../../ui/Button";
import { Disclosure } from "../../ui/Accordion";
import { timestamp } from "../../ui/format";
import { CursorPagination } from "../../ui/Pagination";

export const documentSources = {
  get initial() { return t("初始文档"); },
  get disk() { return t("磁盘编辑"); },
  get editor() { return t("界面编辑"); },
  get restore() { return t("历史恢复"); },
  get conflict() { return t("冲突副本"); },
};

export function DocumentVersion({ file, hideMissing }: { file: BotDocument; hideMissing?: boolean }) {
  return <span className="document-version">
    <span>{documentSources[file.origin]}</span>
    <span>{t("版本 ")}<code>{file.revision}</code></span>
    {timestamp(file.updated_at)}
    {file.restore_revision && <span>{t("恢复自 ")}<code>{file.restore_revision}</code></span>}
    {!hideMissing && file.missing && <span>{t("文件已删除")}</span>}
  </span>;
}

function changes(before: string, after: string) {
  const left = before ? before.split("\n") : [], right = after ? after.split("\n") : [];
  let start = 0, end = left.length, next = right.length;
  while (start < end && start < next && left[start] === right[start]) start++;
  while (start < end && start < next && left[end - 1] === right[next - 1]) {
    end--;
    next--;
  }
  const width = next - start + 1;
  const size = width * (end - start + 1);
  const matches = size <= 500000 ? new Uint32Array(size) : undefined;
  if (matches) {
    for (let i = end - 1; i >= start; i--) {
      for (let j = next - 1; j >= start; j--) {
        const index = (i - start) * width + j - start;
        matches[index] = left[i] === right[j] ? 1 + matches[index + width + 1] :
          Math.max(matches[index + 1], matches[index + width]);
      }
    }
  }
  const groups: { kind: string; text: string }[] = [];
  function line(kind: string, number: number, text: string) {
    const value = kind + " " + number + "  " + text.replace(/\r$/, "␍") + "\n";
    const previous = groups.at(-1);
    if (previous?.kind === kind) previous.text += value;
    else groups.push({ kind, text: value });
  }
  let i = start, j = start;
  while (i < end || j < next) {
    const index = (i - start) * width + j - start;
    if (i < end && j < next && left[i] === right[j]) {
      line(" ", j + 1, left[i++]);
      j++;
    } else if (i < end && (j === next || !matches || matches[index + width] >= matches[index + 1])) {
      line("-", i + 1, left[i++]);
    } else line("+", j + 1, right[j++]);
  }
  return groups;
}

export function DocumentDiff({ before, after, label, unchanged }: {
  before: string; after: string; label: string; unchanged: string;
}) {
  const diff = useMemo(() => changes(before, after), [before, after]);
  return <pre className="document-diff" aria-label={label} tabIndex={0}>
    {diff.length ? diff.map((group, index) => <span key={index} data-line={group.kind}>{group.text}</span>) : unchanged}
  </pre>;
}

function VersionDiff({ disk, version }: { disk: BotDocument; version: BotDocument }) {
  return <div className="ws-stack">
    <h4>{t("恢复后的变化")}</h4>
    <DocumentDiff before={disk.content} after={version.content} label={t("版本差异")}
      unchanged={!!disk.missing === !!version.missing ? t("与磁盘内容相同") : version.missing ? t("删除空文件") : t("创建空文件")} />
    <Disclosure label={t("查看历史原文")}>
      <pre tabIndex={0}>{version.missing ? t("此版本已删除文件。") : version.content || t("空文件")}</pre>
    </Disclosure>
  </div>;
}

export function DocumentHistory({ bot, disk, disabled, restore }: {
  bot: string; disk: BotDocument; disabled: boolean; restore: (file: BotDocument) => void;
}) {
  const [before, setBefore] = useState("");
  const [selected, setSelected] = useState("");
  const [attempt, retry] = useReducer(value => value + 1, 0);
  const url = query(documentPath(bot, disk.kind) + "/versions", { before, limit: 10 });
  const result = useQuery<Page<BotDocument>>(url, attempt);
  const valid = result.data && validVersions(result.data, bot, disk);
  const items = valid ? result.data?.items ?? [] : [];
  const error = result.error || (result.data && !valid && t("版本与所选文档不符。"));
  const more = valid && result.data?.next_cursor;
  const version = items.find(item => item.revision === selected);
  return <section className="document-history ws-stack" aria-label={t("版本历史")}>
    {error ? <AlertBanner size="sm" variant="danger" title={t("历史读取失败，{0}", error)}
      action={{ label: t("重试读取历史"), onClick: retry }} /> :
      !result.data ? <p role="status">{t("正在读取版本历史…")}</p> : !items.length ?
      <EmptyState compact announce={false} variant="no-results" title={t("暂无历史版本")} /> : <div className="document-versions">
        {items.map(item => <button type="button" key={item.revision} aria-label={t("查看版本 {0}", item.revision)}
          aria-pressed={version === item} onClick={() => setSelected(item.revision)}>
          <DocumentVersion file={item} />
          {disk.revision === item.revision && <span>{t("当前")}</span>}
        </button>)}
      </div>}
    <CursorPagination aria-label={t("版本历史分页")}
      first={before ? { label: t("回到最新版本"), onClick: () => setBefore("") } : undefined}
      next={more && more !== before ? { label: t("查看更早版本"), onClick: () => setBefore(more) } : undefined} />
    {version && !error && <>
      <VersionDiff disk={disk} version={version} />
      {version.revision !== disk.revision && <div className="button-row">
        <Button type="button" variant="secondary" disabled={disabled} onClick={() => restore(version)}>{t("恢复此版本")}</Button>
      </div>}
    </>}
  </section>;
}
