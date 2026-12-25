export type DiffStatCell = "add" | "del" | "empty";

export function splitFilePath(filePath: string): { dir: string; name: string } {
  const normalized = filePath.replaceAll("\\", "/");
  const slash = normalized.lastIndexOf("/");
  if (slash < 0) return { dir: "", name: normalized };
  return { dir: normalized.slice(0, slash + 1), name: normalized.slice(slash + 1) };
}

export function diffStatCells(
  additions: number,
  deletions: number,
  options?: { scale?: "ratio" | "magnitude"; maxTotal?: number },
): DiffStatCell[] {
  const add = Number.isFinite(additions) && additions > 0 ? Math.floor(additions) : 0;
  const del = Number.isFinite(deletions) && deletions > 0 ? Math.floor(deletions) : 0;
  const total = add + del;
  if (total === 0) return ["empty", "empty", "empty", "empty", "empty"];

  const scale = options?.scale ?? "ratio";
  let filled = 5;
  if (scale === "magnitude") {
    const ceiling = Math.max(options?.maxTotal ?? 70, 70);
    filled = Math.min(5, Math.max(1, Math.round((5 * Math.log2(1 + total)) / Math.log2(1 + ceiling))));
    if (add > 0 && del > 0 && filled < 2) filled = 2;
  }

  let addCells = 0;
  let delCells = 0;
  if (add > 0 && del === 0) {
    addCells = filled;
  } else if (del > 0 && add === 0) {
    delCells = filled;
  } else {
    addCells = Math.min(filled - 1, Math.max(1, Math.round((add / total) * filled)));
    delCells = filled - addCells;
  }

  const cells: DiffStatCell[] = [];
  for (let i = 0; i < addCells; i++) cells.push("add");
  for (let i = 0; i < delCells; i++) cells.push("del");
  while (cells.length < 5) cells.push("empty");
  return cells;
}

export function DiffStat({
  additions,
  deletions,
  scale = "ratio",
  maxTotal,
  muted,
}: {
  additions: number;
  deletions: number;
  scale?: "ratio" | "magnitude";
  maxTotal?: number;
  muted?: boolean;
}) {
  const cells = diffStatCells(additions, deletions, { scale, maxTotal });
  return <span className="diffstat" aria-hidden="true" data-muted={muted || undefined}>
    {cells.map((kind, index) => <i key={index} className="diffstat-cell" data-kind={kind} />)}
  </span>;
}

export function SignedCounts({
  additions,
  deletions,
  struck,
}: {
  additions: number;
  deletions: number;
  struck?: boolean;
}) {
  return <span className="change-line-counts" data-struck={struck || undefined}>
    <span className="change-add" data-zero={additions === 0 || undefined}>+{additions}</span>
    <span className="change-del" data-zero={deletions === 0 || undefined}>−{deletions}</span>
  </span>;
}
