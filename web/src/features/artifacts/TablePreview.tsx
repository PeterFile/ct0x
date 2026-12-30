import { useEffect, useMemo, useState } from "react";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import type { PreviewProps, PreviewSource } from "./preview";
import { TableGrid } from "./TableGrid";
import { cellAt, compareSheets, delimiters, relocate, type TableBook, type TextOptions } from "./tableModel";
import "./table-preview.css";

type ReadResult = { book?: TableBook; error?: string };

function useBook(source?: PreviewSource) {
  const [options, setOptions] = useState<TextOptions>({});
  const [result, setResult] = useState<ReadResult>();
  const url = source?.url, path = source?.version.path, size = source?.version.size;
  useEffect(() => {
    if (!url || !path) return;
    if (size && size > 64 << 20) {
      setResult({ error: "表格超过 64 MiB，无法在线预览" });
      return;
    }
    let reader: Worker;
    try {
      reader = new Worker(new URL("./tableReader.worker.ts", import.meta.url), { type: "module" });
    } catch {
      setResult({ error: "当前环境无法加载表格预览" });
      return;
    }
    const timer = setTimeout(() => finish({ error: "表格读取超时，请检查文件规模和内容" }), 30000);
    function finish(next: ReadResult) {
      clearTimeout(timer);
      reader.terminate();
      setResult(next);
    }
    reader.onmessage = ({ data }: MessageEvent<ReadResult>) => finish(data);
    reader.onerror = () => finish({ error: "当前环境无法加载表格预览" });
    reader.postMessage({ url, path, options });
    return () => { clearTimeout(timer); reader.terminate(); };
  }, [url, path, size, options]);
  const menu = source && result && /\.(csv|tsv)$/i.test(source.version.path) && <details>
    <summary>v{source.version.version} · {result.book?.info ?? "读取选项"}</summary>
    <Select aria-label="表格编码" value={options.encoding ?? ""} onChange={event => {
      setResult(undefined);
      setOptions({ ...options, encoding: event.target.value });
    }}>
      <option value="">自动识别编码</option>
      <option value="utf-8">UTF-8</option>
      <option value="gb18030">GBK / GB18030</option>
      <option value="utf-16le">UTF-16 LE</option>
      <option value="utf-16be">UTF-16 BE</option>
      <option value="big5">Big5</option>
    </Select>
    <Select aria-label="分隔符" value={options.delimiter ?? ""} onChange={event => {
      setResult(undefined);
      setOptions({ ...options, delimiter: event.target.value });
    }}>
      <option value="">自动识别分隔符</option>
      {Array.from(delimiters, ([value, name]) => <option key={value} value={value}>{name}</option>)}
    </Select>
  </details>;
  return { menu, ...result };
}

export default function TablePreview(props: PreviewProps) {
  return <Workbook key={JSON.stringify([props.version.id, props.compare?.version.id])} {...props} />;
}

function Workbook({ url, version, resourceURL, compare, onLocation, focus, ...events }: PreviewProps) {
  const current = useBook({ url, version, resourceURL });
  const earlier = useBook(compare);
  const [selected, setSelected] = useState("");
  const [change, setChange] = useState<number>();
  const left = earlier.book?.sheets, right = current.book?.sheets;
  const names = Array.from(new Set([...(right ?? []), ...(left ?? [])].map(sheet => sheet.name)));
  const sheetName = selected && names.includes(selected) ? selected : names[0];
  const a = left?.find(sheet => sheet.name === sheetName);
  const b = right?.find(sheet => sheet.name === sheetName);
  const diff = useMemo(() => a && b ? compareSheets(a, b) : undefined, [a, b]);
  const original = focus?.version_id === version.id;
  const target = useMemo(() => {
    if (!focus) return;
    const sheet = right?.find(s => s.name === focus.anchor.sheet);
    return sheet && relocate(sheet, focus.anchor, original);
  }, [right, focus?.anchor, focus?.id, original]);
  const priorTarget = useMemo(() => {
    if (!focus || focus.version_id !== compare?.version.id) return;
    const sheet = left?.find(s => s.name === focus.anchor.sheet);
    return sheet && relocate(sheet, focus.anchor, true);
  }, [left, focus?.anchor, focus?.id, focus?.version_id, compare?.version.id]);
  useEffect(() => {
    if (!focus || !right || compare && !left) return;
    if (target || priorTarget) setSelected(focus.anchor.sheet!);
    setChange(undefined);
    onLocation?.(target ? original ? "original" : "located" : "uncertain");
  }, [focus?.id, right, left, target, priorTarget, original]);
  const active = change !== undefined && diff?.addresses[change];
  const jump = useMemo(() => typeof active === "number" ? cellAt(Math.floor(active / 16384), active % 16384) : undefined, [active]);
  const currentError = [earlier.error && "旧版 · " + earlier.error, current.error].filter(Boolean).join("。");
  const loading = !current.book || !!compare && !earlier.book;
  const warnings = Array.from(new Set([current.book?.warning, earlier.book?.warning].filter(Boolean)));
  const moved = a && b && left?.indexOf(a) !== right?.indexOf(b);
  const next = (step: number) => {
    const count = diff?.addresses.length;
    if (!count) return;
    setChange(index => ((index ?? (step < 0 ? 0 : -1)) + step + count) % count);
  };
  return <div className="artifact-table">
    <header>
      <div>
        {!!names.length && !current.menu && <Select key={String(!!left && !!right)} aria-label="工作表" value={sheetName} onChange={e => { setSelected(e.target.value); setChange(undefined); }}>
          {names.map(name => {
            const oldSheet = left?.find(s => s.name === name);
            const sheet = right?.find(s => s.name === name);
            const action = !left || !right ? "" : !oldSheet ? " · 新增" : !sheet ? " · 移除" : "";
            return <option key={name} value={name}>{name}{action}{sheet?.hidden || oldSheet?.hidden ? " · 隐藏" : ""}</option>;
          })}
        </Select>}
        {a && <span>{a.rows.length} 行 × {a.columns} 列{b && " → "}</span>}
        {b && <span>{b.rows.length} 行 × {b.columns} 列</span>}
        {earlier.menu}{current.menu}
        {!current.menu && current.book && <span>{current.book.info}</span>}
      </div>
      {diff && <div>
        <span>{diff.structure}{moved && "工作表顺序变化 · "}{diff.mergeChanged && "合并区域变化 · "}按坐标比较 · {diff.addresses.length} 处不同</span>
        {!!diff.addresses.length && <>
          <Button size="xs" variant="ghost" onClick={() => next(-1)}>上一处</Button>
          <Button size="xs" variant="ghost" onClick={() => next(1)}>下一处</Button>
          {change !== undefined && <span>第 {change + 1} 处</span>}
        </>}
      </div>}
      {warnings.map(message => <p key={message}>{message}</p>)}
      {currentError ? <p role="alert">{currentError}</p> : loading && <p role="status">正在读取表格…</p>}
    </header>
    <div className="artifact-table-sides">
      {([a, b] as const).map((sheet, i) => {
        const side = i === 0 ? compare?.version : version;
        if (!side || !sheet) return null;
        const hit = jump && jump.row < sheet.rows.length && jump.col < sheet.columns ? jump : undefined;
        const mark = focus?.anchor.sheet === sheetName && change === undefined ? i === 0 ? priorTarget : target : undefined;
        return sheet.rows.length && sheet.columns ? (
          <TableGrid key={JSON.stringify([side.id, sheetName])} version={side} sheet={sheet} changes={diff?.addresses} previous={i === 0}
            locate={hit ?? mark} {...events} />
        ) : <p key={side.id}>第 {side.version} 版工作表为空</p>;
      })}
    </div>
  </div>;
}
