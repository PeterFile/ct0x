import { useEffect, useId, useState, type PointerEvent } from "react";
import { resolveAppearance, type Appearance } from "./appearance";
import { blob, front } from "./outlines.json";
import "./motion.css";

const symbols = {
  thinking: { boost: .5, center: .47635, scale: .20408 },
  waiting: { boost: .14, center: .5, scale: .16627 },
  question: { boost: .28, center: .65222, scale: .11377 },
};
type SymbolMood = keyof typeof symbols;
type Turn = "working" | "responding";
export type AvatarMood = SymbolMood | Turn | "idle" | "blocked" | "completed" | "unknown";
type Shape = Appearance["shape"]["id"];
type Outline = { body: string; left: string; right: string; stem?: string; facet?: string } | { body: string };
type Angles = {
  frames: Record<number, { core: string; pose: number }>;
  turns: Record<Turn, Outline>[];
};

const poses = import.meta.glob<Angles>("./poses/*.json", { import: "default" });
const spheres: Record<number, string> = blob;
const orbit = [
  [84.69, 132.23, 6, .18], [64.46, 108, 7.72, 1], [113.07, 92.44, 12, 1],
  [163.34, 107.04, 7.99, 1], [145.8, 131.64, 6, .18],
];

function SymbolPose({ mood, size, core }: { mood: SymbolMood; size: number; core: string }) {
  const { boost, center, scale } = symbols[mood];
  const t = Math.min(1, Math.max(0, (size - 44) / 90));
  const zoom = (1 + boost * (1 - t * t * (3 - 2 * t))).toFixed(5);
  const pivot = (size * .50057).toFixed(2);
  const half = size / 2;
  return <g transform={`translate(${pivot} ${pivot}) scale(${zoom}) translate(-${pivot} -${pivot})`}>
    <g className="avatar-symbol" transform={`translate(${half} ${half}) scale(${(size * .6 / 228.541).toFixed(5)}) translate(-114.2705 -114.2705)`}>
      {mood === "thinking" && <>
        <circle cx="52.27" cy="113.51" r="19.27" opacity=".542" />
        <circle cx="176.27" cy="113.51" r="19.27" opacity=".542" />
      </>}
      {mood === "waiting" && orbit.map(([x, y, radius, opacity]) =>
        <circle key={x} cx={x} cy={y} r={radius} opacity={opacity} />)}
      {mood === "question" && <path transform="translate(0 -26)"
        d="M99.2705 81.2705A15 15 0 0 1 129.2705 81.2705L122.7705 153.7705A8.5 8.5 0 0 1 105.7705 153.7705Z" />}
    </g>
    <g className="avatar-core" transform={`translate(${half} ${(size * center).toFixed(2)}) scale(${scale}) translate(-${half} -${half})`}>
      <path d={core} />
    </g>
  </g>;
}

function Face({ outline, size, mood }: { outline: Outline; size: number; mood?: AvatarMood }) {
  const id = useId();
  const sphere = !("left" in outline);
  if (sphere && !mood) return <path d={outline.body} fillRule="evenodd" />;
  const [body, left, right] = sphere ? outline.body.match(/M[^M]+/g)! : [outline.body, outline.left, outline.right];
  const extent = Math.round(size * 5 / 6);
  const offset = (size - extent) / 2;
  const scale = (extent / 144).toFixed(6);
  const transform = sphere ? undefined : `matrix(${scale} 0 0 ${scale} ${offset} ${offset})`;
  return <>
    {sphere && <path className="avatar-sphere" d={outline.body} fillRule="evenodd" />}
    <defs>
      <g id={id}><path d={body} /></g>
      <mask id={id + "-eyes"} maskUnits="userSpaceOnUse" x="0" y="0" width="144" height="144">
        <rect width="144" height="144" fill="white" />
        <g className="avatar-gaze" fill="black">
          <g className="avatar-eyes">
            <path d={left} />
            <path d={right} />
          </g>
          {(mood === "blocked" || mood === "completed") && <g className="avatar-expression">
            <path d={left} />
            <path d={right} />
          </g>}
        </g>
      </mask>
    </defs>
    <g className={sphere ? "avatar-sphere-live" : undefined} transform={transform}>
      <use href={"#" + id} mask={`url(#${id}-eyes)`} />
      {"stem" in outline && <path d={outline.stem} fill="#3d3d3d" />}
      {"facet" in outline && <path d={outline.facet} fill="#525252" />}
    </g>
  </>;
}

function Action({ shape, size, mood }: { shape: Shape; size: number; mood: Turn | SymbolMood }) {
  const [angles, setAngles] = useState<Angles>();
  useEffect(() => {
    let active = true;
    poses[`./poses/${shape}.json`]().then(data => {
      if (active) setAngles(data);
    }, () => {});
    return () => { active = false; };
  }, [shape]);
  if (!angles) return <Face outline={resting(shape, size)} size={size} mood={mood} />;
  const frame = angles.frames[size] ?? angles.frames[40];
  const view = angles.frames[size] ? size : 40;
  return <g transform={view === size ? undefined : `scale(${size / view})`}>
    {mood === "working" || mood === "responding"
      ? <Face outline={angles.turns[frame.pose][mood]} size={view} mood={mood} />
      : <SymbolPose mood={mood} size={view} core={frame.core} />}
  </g>;
}

function resting(shape: Shape, size: number): Outline {
  return shape === "blob" ? { body: spheres[size] ?? blob[40] } : front[shape];
}

function follow(event: PointerEvent<SVGSVGElement>) {
  if (event.pointerType === "touch") return;
  const svg = event.currentTarget;
  const box = svg.getBoundingClientRect();
  svg.style.setProperty("--gaze-x", `${(event.clientX - box.left) / box.width * 36 - 18}%`);
  svg.style.setProperty("--gaze-y", `${(event.clientY - box.top) / box.height * 46 - 23}%`);
}

export function Portrait({ appearance, size, mood }: { appearance: Appearance; size: number; mood?: AvatarMood }) {
  const { shape, tint } = resolveAppearance(appearance);
  const view = shape.id === "blob" && !spheres[size] ? 40 : size;
  return <svg width={size} height={size} viewBox={`0 0 ${view} ${view}`} aria-hidden="true"
    className="avatar-art" data-shape={shape.id} data-mood={mood} fill={tint.color}
    onPointerMove={mood === "idle" ? follow : undefined}>
    <g className="avatar-figure">
      {mood === "idle" || mood === "blocked" || mood === "completed" || mood === "unknown" || !mood
        ? <Face outline={resting(shape.id, view)} size={view} mood={mood} />
        : <Action key={shape.id} shape={shape.id} mood={mood} size={view} />}
    </g>
  </svg>;
}
