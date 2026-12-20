const states = {
  idle: "idle", working: "working", responding: "streaming", thinking: "thinking",
  waiting: "waiting", question: "alerting", blocked: "blocked", completed: "finished", unknown: "sleeping",
};

function reference(host, items, engine) {
  Object.defineProperty(window, "la", { value: 2 });
  const actors = items.map(({ id, shape, tint, size }) => {
    const box = document.createElement("div");
    box.style.width = box.style.height = size + "px";
    host.append(box);
    const actor = engine.createAvatar(box, { id, seed: id, shape, color: tint, size, state: "idle" });
    let idle = true;
    box.onpointerenter = () => { if (idle) actor.update({ isFollowingPointer: true }); };
    box.onpointerleave = () => actor.update({ isFollowingPointer: false });
    return mood => {
      idle = mood === "idle";
      actor.update({ state: states[mood], isFollowingPointer: idle && box.matches(":hover") });
    };
  });
  return mood => actors.forEach(change => change(mood));
}

window.start = async ({ shapes, colors, sizes, engine }) => {
  const subject = engine ? null : await import("./subject.js");
  const host = document.querySelector("main");
  host.style.gridTemplateColumns = `repeat(${shapes.length}, ${sizes[0]}px)`;
  const items = sizes.flatMap(size => shapes.map((shape, i) => ({
    id: `member-${size}-${shape}`, shape, tint: colors[i % colors.length], size,
  })));

  let now = 0, serial = 0;
  const pending = new Map();
  window.requestAnimationFrame = callback => { pending.set(++serial, callback); return serial; };
  window.cancelAnimationFrame = id => pending.delete(id);
  performance.now = () => now;
  const change = engine ? reference(host, items, engine) : subject.mount(host, items);
  if (!engine) change("idle");
  const starts = new WeakMap();
  window.advance = ({ time, mood }) => {
    now = time;
    if (mood) change(mood);
    for (const [id, draw] of Array.from(pending)) {
      if (pending.delete(id)) draw(now);
    }
    for (const animation of document.getAnimations()) {
      if (!starts.has(animation)) {
        starts.set(animation, now);
        animation.pause();
      }
      animation.currentTime = now - starts.get(animation);
    }
  };
};
