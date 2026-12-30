import { Component, createRef, useLayoutEffect, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Avatar } from "../Avatar";
import { useReduce } from "../ui/useReduce";

type Props = { anchor: RefObject<HTMLSpanElement | null>; docked: boolean };
type Positions = Map<string, DOMRect>;
type Flight = { target: HTMLElement; docked: boolean; moves: { id: string; from: DOMRect; to: DOMRect }[] };

function positions(group: HTMLElement | null) {
  const result: Positions = new Map();
  for (const item of group?.querySelectorAll<HTMLElement>("[data-avatar-id]") ?? []) {
    const rect = item.querySelector(".avatar-art")?.getBoundingClientRect();
    if (rect?.width && rect.bottom > 0 && rect.top < window.innerHeight) result.set(item.dataset.avatarId!, rect);
  }
  return result;
}

function trajectory({ from, to }: Flight["moves"][number], index: number) {
  const dx = from.x - to.x + (from.width - to.width) / 2;
  const dy = from.y - to.y + (from.height - to.height) / 2;
  const side = index % 2 ? 1 : -1;
  const bend = Math.min(1, Math.hypot(dx, dy) / 56);
  return Array.from({ length: 25 }, (_, frame) => {
    const t = frame / 24;
    const arc = 4 * t * (1 - t) * bend;
    const x = dx * (1 - t) + arc * side * 13;
    const y = dy * (1 - t) - arc * 7;
    const scale = from.width / to.width * (1 - t) + t + arc * 0.055;
    return { transform: `translate3d(${x}px,${y}px,0) rotate(${arc * side * 8}deg) scale(${scale})` };
  });
}

function MovingFaces({ flight, layer, finish }: {
  flight: Flight; layer: RefObject<HTMLSpanElement | null>; finish: () => void;
}) {
  const { target, docked, moves } = flight;
  useLayoutEffect(() => {
    const group = layer.current!;
    let width: number | undefined;
    const parent = target.closest(".im-context");
    const observer = parent && typeof ResizeObserver !== "undefined" ? new ResizeObserver(([entry]) => {
      if (width !== undefined && width !== entry.contentRect.width) finish();
      width = entry.contentRect.width;
    }) : undefined;
    if (parent) observer?.observe(parent);
    function scroll(event: Event) {
      if (event.target instanceof Element && event.target.contains(target)) finish();
    }
    document.addEventListener("visibilitychange", finish);
    window.addEventListener("resize", finish);
    window.addEventListener("scroll", scroll, true);
    target.style.visibility = "hidden";
    const animations = Array.from(group.children, (node, index) => node.animate(trajectory(moves[index], index), {
      duration: 380, delay: 32 * (docked ? moves.length - 1 - index : index),
      easing: "cubic-bezier(.23,.72,.28,1)", fill: "backwards",
    }));
    const last = animations[docked ? 0 : animations.length - 1];
    last.onfinish = last.oncancel = finish;
    return () => {
      last.onfinish = last.oncancel = null;
      for (const animation of animations) animation.cancel();
      target.style.removeProperty("visibility");
      observer?.disconnect();
      document.removeEventListener("visibilitychange", finish);
      window.removeEventListener("resize", finish);
      window.removeEventListener("scroll", scroll, true);
    };
  }, [target, moves, docked, layer, finish]);

  return createPortal(<span ref={layer} className="channel-flight" aria-hidden="true">
    {moves.map(({ id, to }) => <span key={id} data-avatar-id={id} style={{ left: to.x, top: to.y }}>
      <Avatar id={id} size={to.width} />
    </span>)}
  </span>, document.body);
}

class Transfer extends Component<Props, { flight: Flight | null }, Positions | null> {
  state: { flight: Flight | null } = { flight: null };
  private layer = createRef<HTMLSpanElement>();
  private finish = () => this.setState({ flight: null });

  getSnapshotBeforeUpdate(previous: Props) {
    return previous.docked === this.props.docked || document.hidden ? null : positions(this.layer.current ?? this.props.anchor.current);
  }

  componentDidUpdate(_previous: Props, _state: unknown, from: Positions | null) {
    const target = this.props.anchor.current;
    if (from?.size && target?.animate) {
      const moves = Array.from(positions(target)).flatMap(([id, to]) => {
        const start = from.get(id);
        return start ? [{ id, from: start, to }] : [];
      });
      if (moves.length === target.querySelectorAll("[data-avatar-id]").length && moves.length) {
        this.setState({ flight: { target, docked: this.props.docked, moves } });
        return;
      }
    }
    const active = this.state.flight;
    if (active) {
      const ids = target?.querySelectorAll<HTMLElement>("[data-avatar-id]");
      if (active.target !== target || ids?.length !== active.moves.length ||
          active.moves.some(({ id }, index) => ids[index].dataset.avatarId !== id)) this.finish();
    }
  }

  render() {
    return this.state.flight && <MovingFaces flight={this.state.flight} layer={this.layer} finish={this.finish} />;
  }
}

export function ChannelAvatarMotion(props: Props) {
  const reduced = useReduce();
  return reduced ? null : <Transfer {...props} />;
}
