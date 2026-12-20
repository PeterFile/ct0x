import { useId } from "react";
import { resolveAppearance, type Appearance } from "./appearance";
import { blob, front } from "./outlines.json";

const running = { path: "M35 31a4 4 0 1 1-4-4", color: "#fee292" };
const indicators = {
  idle: null,
  thinking: running,
  working: running,
  responding: running,
  waiting: null,
  question: { path: "M31 28v4m0 3v.2", color: "#fee292" },
  blocked: { path: "M27 31h8", color: "#ff9c96" },
  completed: { path: "M27 31l3 3 5-6", color: "#79e6ac" },
  unknown: { path: "M28 29q3-4 6 0 0 2-3 3m0 3v.2", color: "#d2d8e3" },
} as const;
export type AvatarMood = keyof typeof indicators;

const spheres: Record<number, string> = blob;

export function Portrait({ appearance, size, mood }: { appearance: Appearance; size: number; mood?: AvatarMood }) {
  const { shape, tint } = resolveAppearance(appearance);
  const mask = useId();
  const mark = mood && indicators[mood];
  const outline = shape.id === "blob" ? undefined : front[shape.id];
  const extent = Math.round(size * 5 / 6);
  const offset = (size - extent) / 2;
  return <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} aria-hidden="true"
    className="avatar-art" data-shape={shape.id} data-mood={mood} fill={tint.color}>
    <g className="avatar-figure">
      {outline ? <g transform={`translate(${offset} ${offset}) scale(${(extent / 144).toFixed(6)})`}>
        <mask id={mask} maskUnits="userSpaceOnUse" x="0" y="0" width="144" height="144">
          <rect width="144" height="144" fill="white" />
          <g className="avatar-eyes" fill="black">
            <path d={outline.left} />
            <path d={outline.right} />
          </g>
        </mask>
        <path d={outline.body} mask={`url(#${mask})`} />
        {shape.id === "pumpkin" && <path d={front.pumpkin.stem} fill="#3d3d3d" />}
      </g> : <path d={spheres[size] ?? blob[40]} fillRule="evenodd"
        transform={spheres[size] ? undefined : `scale(${size / 40})`} />}
    </g>
    {mark && <g className="avatar-mark" transform={`scale(${size / 40})`}>
      <circle cx="31" cy="31" r="8" fill="#242535" />
      <path strokeLinecap="round" fill="none" strokeWidth="2.5" stroke={mark.color} d={mark.path} />
    </g>}
  </svg>;
}
