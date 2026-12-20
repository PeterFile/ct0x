import { client, type AvatarBody, type AvatarFrame, type Paint } from "@ronglecat/avatar-engine";

type Point = [number, number];
type Projection = { body: Point[][]; eyes: Point[][]; center: Point; radius: number };
type Layer = { shape: Projection; weight: number };
type Morph = { core: { round: number } };
type Spring = { x: number; v: number; t: number };

declare module "@ronglecat/avatar-engine" {
  interface ClientRenderer {
    _r(seconds: number): number;
    hr(spring: Spring, frequency: number, damping: number, seconds: number): void;
    vr(progress: number): number;
    Lg: number[];
    Bg(frame: AvatarFrame, body: string, size: number): Projection;
    Qp(values: number[][]): number[];
    Yp(shape: Projection): Point[][];
    Zp(paths: Point[][], center: Point): number[];
    $p(paths: Point[][], center: Point, angles: number[]): Point[];
    om(layers: { outline: Point[]; weight: number }[]): Point[];
    Ig(morph: unknown, size: number): Morph;
    Wg(morph: Morph, center: Point, radius: number, angles: number[]): Point[];
    sm(from: Point[], to: Point[], amount: number): Point[];
    Vg(frame: AvatarFrame, size: number): object;
    Ug(image: object, paint: Paint, id: string, extent: string): unknown;
  }
}

function eyeContour(points: Point[]) {
  const mean = (axis: 0 | 1) => points.reduce((sum, p) => sum + p[axis], 0) / points.length;
  const center: Point = [mean(0), mean(1)];
  const y = center[1];
  const area = points.reduce((sum, [x, y], i) => {
    const [a, b] = points[(i + 1) % points.length];
    return sum + x * b - y * a;
  }, 0);
  if (area < 0) points = points.slice().reverse();
  let right = -Infinity, start = 0;
  points.forEach(([x, top], i) => {
    const [end, bottom] = points[(i + 1) % points.length];
    if (top > y || bottom <= y) return;
    const cut = x + (end - x) * (y - top) / (bottom - top);
    if (cut > right) { right = cut; start = i + 1; }
  });
  if (!Number.isFinite(right)) return { center, at: () => center, stops: [] };
  const loop: Point[] = [[right, y], ...points.slice(start), ...points.slice(0, start), [right, y]];
  const distance = [0];
  for (let i = 1; i < loop.length; i++) {
    const [x, y] = loop[i], [a, b] = loop[i - 1];
    distance.push(distance[i - 1] + Math.hypot(x - a, y - b));
  }
  const perimeter = distance[distance.length - 1];
  const stops = distance.map(d => d / perimeter).filter(t => t < 1);
  let segment = 0;
  function at(t: number): Point {
    while (segment + 1 < stops.length && stops[segment + 1] <= t) segment++;
    const [x, y] = loop[segment], [a, b] = loop[segment + 1];
    const progress = (t - stops[segment]) / ((stops[segment + 1] ?? 1) - stops[segment]);
    return [x + (a - x) * progress, y + (b - y) * progress];
  }
  return { at, stops, center };
}

const eyeSamples = Array.from({ length: 96 }, (_, i) => i / 96);

function blendEyes(layers: Layer[]) {
  type Eye = ReturnType<typeof eyeContour> & { weight: number };
  const groups: Eye[][] = [];
  for (const { shape, weight } of layers) {
    let next = 0;
    for (const points of shape.eyes) {
      if (!points.length) continue;
      const eye = eyeContour(points);
      let best = Infinity, index = groups.length;
      for (let i = next; i < groups.length; i++) {
        const [x, y] = groups[i][0].center;
        const distance = Math.hypot(x - eye.center[0], y - eye.center[1]);
        if (distance < best) { best = distance; index = i; }
      }
      (groups[index] ??= []).push({ ...eye, weight });
      next = index + 1;
    }
  }
  return groups.map(group => {
    const stops = client.Qp([eyeSamples, ...group.map(eye => eye.stops)]);
    const outlines = group.map(({ at, weight }) => ({ outline: stops.map(at), weight }));
    if (group.length < layers.length) {
      const missing = 1 - group.reduce((sum, eye) => sum + eye.weight, 0);
      outlines.push({ outline: stops.map(() => group[0].center), weight: missing });
    }
    return client.om(outlines);
  });
}

function blend(frame: AvatarFrame, bodies: AvatarFrame["bodies"], size: number, paint: Paint, id: string) {
  const layers = bodies.map(({ body, weight }) => ({ shape: client.Bg(frame, body, size), weight }))
    .sort((a, b) => b.weight - a.weight);
  const { center, radius } = layers[0].shape;
  const angles = client.Qp([client.Lg, ...layers.map(({ shape }) => client.Zp(client.Yp(shape), shape.center))]);
  let body = client.om(layers.map(({ shape, weight }) => ({
    outline: client.$p(client.Yp(shape), shape.center, angles), weight,
  })));
  if (frame.morph) {
    const morph = client.Ig(frame.morph, size);
    body = client.sm(body, client.Wg(morph, center, radius, angles), morph.core.round);
  }
  const image = { ...client.Vg(frame, size), center, body, eyes: blendEyes(layers), painted: [] };
  return client.Ug(image, paint, id, "100%");
}

export function shapeTransition(driver: ReturnType<typeof client.eo>) {
  let bodies = driver.frame().bodies;
  let from: AvatarFrame["bodies"] = [];
  let target = bodies[0].body;
  const spring = { x: 0, v: 0, t: 1 };
  function settle(body: string) {
    driver.setBody(body, { isInstant: true });
    bodies = [{ body, weight: 1 }];
    from = [];
  }

  return {
    change(body: AvatarBody) {
      if (body === "pumpkin" || target === "pumpkin") {
        settle(body);
      } else {
        from = bodies;
        spring.x = spring.v = 0;
      }
      target = body;
    },
    advance(seconds: number) {
      if (!from.length) return;
      const dt = Math.min(.1, seconds);
      const steps = client._r(dt);
      for (let i = 0; i < steps; i++) client.hr(spring, 10, 1, dt / steps);
      const progress = client.vr(spring.x);
      const weights = new Map(from.map(({ body, weight }) => [body, weight * (1 - progress)]));
      weights.set(target, (weights.get(target) ?? 0) + progress);
      const visible = [...weights].filter(([, weight]) => weight > .0001);
      const sum = visible.reduce((total, [, weight]) => total + weight, 0);
      bodies = visible.map(([body, weight]) => ({ body, weight: weight / sum }));
      if (bodies.length === 1 && bodies[0].body === target) settle(target);
    },
    render(size: number, paint: Paint, id: string) {
      return bodies.length > 1 ? blend(driver.frame(), bodies, size, paint, id) : null;
    },
  };
}
