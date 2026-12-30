window.addEventListener("message", async event => {
  if (event.source !== parent || typeof event.data !== "string") return;
  const port = event.ports[0];
  try {
    mermaid.initialize({
      startOnLoad: false, theme: "dark", htmlLabels: false, securityLevel: "strict",
      suppressErrorRendering: true, maxTextSize: 32000, maxEdges: 350,
    });
    const { svg } = await mermaid.render("diagram", event.data);
    const root = document.querySelector("main");
    root.innerHTML = svg;
    const graph = root.querySelector("svg");
    const box = graph.getBoundingClientRect();
    const targets = [];
    for (const item of graph.querySelectorAll("g.node,g.actor,g.cluster,g.classGroup,g.stateGroup,g.task,path.flowchart-link,path.relation,path.transition,[class*=messageLine]")) {
      const edge = item.tagName.toLowerCase() === "path" || item.tagName.toLowerCase() === "line";
      const rect = item.getBoundingClientRect();
      let x = rect.x + rect.width / 2;
      let y = rect.y + rect.height / 2;
      if (edge && item.getTotalLength) {
        const point = item.getPointAtLength(item.getTotalLength() / 2).matrixTransform(item.getScreenCTM());
        x = point.x;
        y = point.y;
      }
      const id = item.dataset.id || item.id.replace(/^diagram-flowchart-(.*)-\d+$/, "$1");
      const label = item.textContent.trim() || id.replace(/^L_(.*)_(.*?)_\d+$/, "$1 → $2");
      targets.push({ kind: edge ? "edge" : "node", id, label: label.slice(0, 90), x: (x - box.x) / box.width, y: (y - box.y) / box.height, width: edge ? 0 : rect.width / box.width, height: edge ? 0 : rect.height / box.height });
    }
    graph.removeAttribute("style");
    graph.setAttribute("width", box.width);
    graph.setAttribute("height", box.height);
    port.postMessage({ svg: new XMLSerializer().serializeToString(graph), targets });
  } catch (error) {
    port.postMessage({ error: true, line: Number(/line\s+(\d+)/i.exec(String(error))?.[1]) });
  }
}, { once: true });
