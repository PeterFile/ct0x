import { client, type AvatarFrame, type Paint } from "@ronglecat/avatar-engine";

type Point = [number, number];
type Segment = { kind: "line"; to: Point } | { kind: "arc"; to: Point; radii: Point; sweep: number };
type Sphere = { size: number; body: string; eyes: string; glow: null; proof: null };

declare module "@ronglecat/avatar-engine" {
  interface ClientRenderer {
    uh(frame: AvatarFrame, radius: number): Segment[][];
    Cm(radii: Point, direction: number): Segment[];
    gh(loop: Segment[], project: (point: Point) => string, radius: number): string;
    Oh(value: number): string;
    ph(shape: Sphere, paint: Paint, id: string, extent: string): unknown;
  }
}

function outline(radii: Point, eyes: Segment[][]) {
  const holes: Segment[][] = [];
  const cuts: Point[][] = [];
  for (const eye of eyes) {
    const arc = eye.at(-1);
    if (arc?.kind !== "arc") {
      holes.push(eye);
      continue;
    }
    const points = eye.slice(0, -1).reverse().map(segment => segment.to);
    points.push(arc.to);
    cuts.push(points);
  }
  if (!cuts.length) return [client.Cm(radii, 1), ...holes];

  const rim: Segment[] = [];
  const turn = 2 * Math.PI;
  const angle = ([x, y]: Point) => Math.atan2(y, x);
  cuts.forEach((points, index) => {
    for (const to of points.slice(1)) rim.push({ kind: "line", to });
    const to = cuts[(index + 1) % cuts.length][0];
    const sweep = (angle(to) - angle(points.at(-1)!) + turn) % turn;
    rim.push({ kind: "arc", to, radii, sweep });
  });
  return [rim, ...holes];
}

export function sphere(frame: AvatarFrame, paint: Paint, size: number, id: string) {
  const radius = frame.zoom * size / 2;
  const [sx, sy] = frame.squash;
  const cx = size / 2 + radius * frame.offset[0];
  const cy = size / 2 - radius * (frame.squashAnchor * (1 - sy) + frame.offset[1]);
  const project = ([x, y]: Point) => `${client.Oh(cx + radius * x)} ${client.Oh(cy - radius * y)}`;
  const loops = outline([Math.abs(sx), Math.abs(sy)], client.uh(frame, radius));
  const body = loops.map(loop => client.gh(loop, project, radius)).join("");
  return client.ph({ size, body, eyes: "", glow: null, proof: null }, paint, id, "100%");
}
