async function mount({ source, base, assets }, port) {
  const send = port.postMessage.bind(port);
  let warned = false;
  function warn() {
    if (!warned) send({ type: "incomplete" });
    warned = true;
  }

  const files = new Map(assets.map(({ url, file }) => [url, file]));
  const local = new Map();
  const virtual = (name, path) => {
    try {
      const url = new URL(name, path);
      return url.origin + url.pathname;
    } catch {
      return "";
    }
  };
  const link = (name, path) => {
    if (/^(?:data:|blob:|#)/i.test(name)) return name;
    const url = local.get(virtual(name, path));
    if (!url) warn();
    return url ? url + (name.includes("#") ? name.slice(name.indexOf("#")) : "") : "data:,";
  };
  const style = (text, path) => text.replace(/url\(\s*("[^"]*"|'[^']*'|[^"'()\s]+)\s*\)|@import\s+("[^"]*"|'[^']*')/gi,
    (_, value, imported) => {
      const name = (value || imported).replace(/^['"]|['"]$/g, "");
      return (imported ? "@import " : "") + "url(" + JSON.stringify(link(name, path)) + ")";
    });

  const sheets = new Map();
  for (const [url, file] of files) {
    if (file.type === "text/css") sheets.set(url, await file.text());
    else local.set(url, URL.createObjectURL(file));
  }
  const visiting = new Set();
  function loadStyle(url) {
    if (visiting.has(url) || local.has(url) || !sheets.has(url)) return;
    visiting.add(url);
    const css = sheets.get(url);
    for (const entry of css.matchAll(/@import\s+(?:url\(\s*)?['"]?([^'"\s)]+)/gi)) loadStyle(virtual(entry[1], url));
    local.set(url, URL.createObjectURL(new Blob([style(css, url)], { type: "text/css" })));
  }
  sheets.forEach((_, url) => loadStyle(url));

  const doc = new DOMParser().parseFromString(source, "text/html");
  doc.querySelectorAll("base,meta[http-equiv],iframe,frame,object,embed,script[type=importmap]").forEach(node => node.remove());
  for (const item of doc.querySelectorAll("link")) {
    if (item.relList.contains("stylesheet")) item.href = link(item.getAttribute("href"), base);
    else item.remove();
  }
  for (const item of doc.querySelectorAll("style")) item.textContent = style(item.textContent, base);
  for (const item of doc.querySelectorAll("[style]")) item.setAttribute("style", style(item.getAttribute("style"), base));
  for (const attr of ["src", "poster", "href"]) {
    for (const item of doc.querySelectorAll("[" + attr + "]")) {
      if (attr === "href" && !item.matches("image,use")) continue;
      item.setAttribute(attr, link(item.getAttribute(attr), base));
    }
  }
  for (const item of doc.querySelectorAll("[srcset]")) {
    const src = item.getAttribute("srcset");
    if (!src.includes("data:")) item.setAttribute("srcset", src.split(",").map(value => {
      const [name, ...args] = value.trim().split(/\s+/);
      return [link(name, base), ...args].join(" ");
    }).join(", "));
  }

  const imports = doc.createElement("script");
  imports.type = "importmap";
  imports.textContent = JSON.stringify({ imports: Object.fromEntries(local) });
  const root = doc.createElement("base");
  root.href = base;
  const policy = document.querySelector("meta[http-equiv]").cloneNode();
  doc.head.prepend(policy, root, imports);

  document.open();
  for (const name of ["RTCPeerConnection", "webkitRTCPeerConnection", "mozRTCPeerConnection"]) {
    Object.defineProperty(window, name, { value: undefined, writable: false, configurable: false });
  }
  const nativeFetch = fetch.bind(window);
  window.fetch = async (input, init) => {
    const path = input instanceof Request ? input.url : String(input);
    if (/^(?:data|blob):/i.test(path)) return nativeFetch(input, init);
    const method = init?.method || input.method || "GET";
    const file = files.get(virtual(path, base));
    if (!file || method.toUpperCase() !== "GET") {
      warn();
      throw new TypeError("只能读取此版本留存的网页资源。");
    }
    return new Response(file);
  };
  addEventListener("error", warn, true);
  addEventListener("unhandledrejection", warn);
  addEventListener("securitypolicyviolation", warn);
  review(port, send);
  addEventListener("click", event => {
    const anchor = event.target.closest?.("a[href]");
    if (!anchor) return;
    event.preventDefault();
    const path = anchor.getAttribute("href");
    if (path.startsWith("#")) document.getElementById(path.slice(1))?.scrollIntoView();
    else warn();
  }, true);
  addEventListener("load", () => send({ type: "ready" }), { once: true });
  document.write("<!doctype html>" + doc.documentElement.outerHTML);
  document.close();
}

addEventListener("message", event => {
  if (event.source !== parent || !event.ports[0]) return;
  const port = event.ports[0];
  mount(event.data, port).catch(() => port.postMessage({ type: "failed" }));
}, { once: true });
