export type TreemapNode = {
  id: string;
  label: string;
  detail?: string;
  value: number;
  children?: readonly TreemapNode[];
};

type Rect = { left: number; top: number; width: number; height: number };
type Tile = Rect & { node: TreemapNode; share: number; tone: number; nested: boolean; parent: boolean };

const gap = 2.5;

function inset(offset: number, size: number, extent: number) {
  const spacing = Math.min(gap, size / 3);
  const scale = 1 + spacing / extent;
  return [offset * scale, size * scale - spacing];
}

export function treemapLayout(data: readonly TreemapNode[], width: number, height: number) {
  const tiles: Tile[] = [];

  function layout(nodes: readonly TreemapNode[], box: Rect, parentShare?: number) {
    if (box.width <= 0 || box.height <= 0) return;
    const items = nodes.filter(item => item.value > 0 && Number.isFinite(item.value)).sort((a, b) => b.value - a.value);
    if (!items.length) return;
    const weights = items.map(item => Math.max(Number.MIN_VALUE, item.value / items[0].value));
    const remaining = [...weights, 0];
    for (let i = items.length - 1; i >= 0; i--) remaining[i] += remaining[i + 1];
    let w = box.width;
    let h = box.height;

    for (let start = 0; start < items.length;) {
      const column = w > h;
      const short = Math.min(w, h);
      const long = Math.max(w, h);
      const worstRatio = (sum: number, last: number) => {
        const ratio = long / short * (sum / remaining[start]);
        return Math.max(ratio * (sum / last), (weights[start] / sum) / ratio);
      };
      let end = start + 1;
      let sum = weights[start];
      while (end < items.length) {
        const next = weights[end];
        if (worstRatio(sum + next, next) > worstRatio(sum, weights[end - 1])) break;
        sum += next;
        end++;
      }

      const depth = long * (sum / remaining[start]);
      let offset = 0;
      for (let i = start; i < end; i++) {
        const node = items[i];
        const span = short * (weights[i] / sum);
        const [x, width] = inset(box.width - w + (column ? 0 : offset), column ? depth : span, box.width);
        const [y, height] = inset(box.height - h + (column ? offset : 0), column ? span : depth, box.height);
        const tile: Tile = {
          node, left: box.left + x, top: box.top + y, width, height,
          share: (parentShare ?? 1) * (weights[i] / remaining[0]),
          tone: parentShare === undefined ? Math.min(i + 1, 7) : 7,
          nested: parentShare !== undefined, parent: false,
        };
        tiles.push(tile);
        if (node.children?.length) {
          const before = tiles.length;
          layout(node.children, {
            left: tile.left + gap, top: tile.top + 28, width: width - 2 * gap, height: height - 28 - gap,
          }, tile.share);
          tile.parent = tiles.length > before;
        }
        offset += span;
      }
      const rest = long * (remaining[end] / remaining[start]);
      if (column) w = rest;
      else h = rest;
      start = end;
    }
  }

  layout(data, { left: 0, top: 0, width, height });
  return tiles;
}
