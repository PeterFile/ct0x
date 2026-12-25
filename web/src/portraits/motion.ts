import { shapeTransition } from "./shapeTransition";
import { bodyFor, client, COMPACT_SIZE, paintOf, type AvatarShape } from "@ronglecat/avatar-engine";
import { sphere } from "./sphere";

declare module "@ronglecat/avatar-engine" {
  interface ClientRenderer {
    u_(seed: string): Parameters<ClientRenderer["go"]>[2]["seed"];
    fa(box: DOMRect, point: { x: number; y: number }, radius: number): [number, number];
    e_(host: Element, tree: unknown): void;
  }
}

type Options = {
  shape: AvatarShape;
  color: string;
  state: string;
  size: number;
  once?: boolean;
  onSettled?: () => void;
};
const pointerEvents = ["pointerenter", "pointermove", "pointerleave", "pointercancel"] as const;
const ONCE_DURATION = 2.2;
const FRONT_CLIP = { name: "front", duration: 0, tracks: {} };

export function animate(host: SVGSVGElement, id: string, seed: string, options: Options, pointer?: { x: number; y: number } | null) {
  const driver = client.eo({ body: bodyFor(options.shape) });
  let transition: ReturnType<typeof shapeTransition> | undefined;
  const machineOptions: Parameters<typeof client.go>[2] & { firstPhase?: number } = {
    seed: client.u_(seed),
    isCompact: options.size < COMPACT_SIZE,
    isResting: false,
    ...(options.once ? { firstPhase: 0 } : {}),
  };
  const machine = client.go(driver, options.state, machineOptions);
  let paint = paintOf(options.color);
  let frame: number | undefined;
  let previous = 0;
  let hovered = false;
  let onceElapsed = 0;
  let settling = false;
  let settled = false;

  function draw() {
    const mixed = transition?.render(options.size, paint, id);
    if (mixed) return client.e_(host, mixed);
    const resolution = Math.round(options.size * client.no(.6) * 100) / 100;
    const pose = driver.frame();
    const plainSphere = pose.bodies.length === 1 && pose.bodies[0].body === "sphere" &&
      pose.morph == null && pose.glow === null && pose.zoom * resolution > 0 && pose.squash.every(axis => axis !== 0);
    const tree = plainSphere
      ? sphere(pose, paint, resolution, id)
      : client.Xg(pose, paint, resolution, id, { displaySize: options.size, extent: "100%" });
    client.e_(host, tree);
  }

  function tick(now: number) {
    const elapsed = now - previous;
    if (elapsed >= 1000 / 60 - 1) {
      previous = now;
      if (!document.hidden) {
        const dt = elapsed / 1000;
        if (options.once) {
          if (!settling) {
            machine.advance(dt);
            driver.advance(dt);
            onceElapsed += Math.min(dt, 0.1);
            if (driver.loopCount >= 1 || onceElapsed >= ONCE_DURATION) {
              settling = true;
              machine.setResting(true);
              driver.setMorph(null);
              driver.holdFace(null);
              (driver.load as (clip: unknown, opts?: { isPlaying?: boolean; phase?: number; transition?: string }) => void)(
                FRONT_CLIP,
                { isPlaying: false, transition: "bridge" },
              );
            }
          } else {
            driver.advance(dt);
          }
          transition?.advance(dt);
          draw();
          if (settling && driver.isSettled) {
            settled = true;
            frame = undefined;
            options.onSettled?.();
            return;
          }
        } else {
          machine.advance(dt);
          driver.advance(dt);
          transition?.advance(dt);
          draw();
        }
      }
    }
    frame = requestAnimationFrame(tick);
  }

  function setVisible(visible: boolean) {
    if (visible && !settled && frame === undefined) {
      previous = performance.now();
      frame = requestAnimationFrame(tick);
    } else if (!visible && frame !== undefined) {
      cancelAnimationFrame(frame);
      frame = undefined;
    }
  }

  function follow(event: PointerEvent) {
    if (event.pointerType === "touch") return;
    driver.setGaze(client.fa(host.getBoundingClientRect(), { x: event.clientX, y: event.clientY }, 2));
  }

  function setFollowing(enabled: boolean) {
    driver.setGazeAlways(enabled);
    if (enabled) {
      window.addEventListener("pointermove", follow, { passive: true });
    } else {
      window.removeEventListener("pointermove", follow);
      driver.setGaze(null);
    }
  }

  function trackHover(event: PointerEvent) {
    if (event.pointerType === "touch") return;
    const inside = event.type === "pointerenter" || event.type === "pointermove";
    if (inside === hovered) return;
    hovered = inside;
    setFollowing(hovered && options.state === "idle");
  }

  if (!options.once) {
    for (const type of pointerEvents) host.addEventListener(type, trackHover);
    if (pointer || host.matches(":hover")) {
      hovered = true;
      setFollowing(options.state === "idle");
      if (pointer && options.state === "idle") {
        driver.setGaze(client.fa(host.getBoundingClientRect(), pointer, 2));
      }
    }
  }
  const observer = typeof IntersectionObserver === "undefined" ? null :
    new IntersectionObserver(entries => setVisible(entries.at(-1)?.isIntersecting ?? true));
  observer?.observe(host);
  draw();
  setVisible(true);

  return {
    update(next: Options) {
      if (options.shape !== next.shape) {
        transition ??= shapeTransition(driver);
        transition.change(bodyFor(next.shape));
      }
      if (options.color !== next.color) paint = paintOf(next.color);
      if (options.state !== next.state && !settling) {
        machine.setState(next.state);
        if (hovered && !next.once) setFollowing(next.state === "idle");
      }
      if (options.size !== next.size) machine.setCompact(next.size < COMPACT_SIZE);
      options = next;
      draw();
    },
    destroy() {
      observer?.disconnect();
      setVisible(false);
      setFollowing(false);
      host.querySelector(":scope > svg")?.remove();
      for (const type of pointerEvents) host.removeEventListener(type, trackHover);
    },
  };
}
