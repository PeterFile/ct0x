async page => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const button = name => page.getByRole("button", { name, exact: true });
  const settings = button("工作区设置");
  await settings.waitFor();
  await page.evaluate(() => {
    const add = (parent, tag, classes) => {
      const node = document.createElement(tag);
      node.className = classes;
      parent.append(node);
      return node;
    };
    const classes = "relative flex before:absolute after:absolute";
    const parent = add(document.body, "div", classes);
    try {
      const ordinary = add(parent, "button", classes);
      const outside = add(ordinary, "span", "grid");
      const root = add(parent, "div", "ui-kit " + classes);
      const inner = add(root, "span", "grid");
      const nested = add(inner, "button", "ui-kit " + classes);
      const isolated = add(parent, "div", classes);
      add(isolated, "button", "ui-kit relative");
      const plain = node => {
        if (getComputedStyle(node).position !== "static" ||
            getComputedStyle(node, "::before").content !== "none" ||
            getComputedStyle(node, "::after").content !== "none") throw Error("组件样式影响了普通元素");
      };
      const component = node => {
        const style = getComputedStyle(node);
        if (style.position !== "relative" || style.display !== "flex" ||
            getComputedStyle(node, "::before").position !== "absolute" ||
            getComputedStyle(node, "::after").position !== "absolute") throw Error("组件根或伪元素样式未生效");
      };
      for (const node of [parent, ordinary, isolated]) plain(node);
      component(root);
      component(nested);
      if (getComputedStyle(inner).display !== "grid" || getComputedStyle(outside).display === "grid") {
        throw Error("组件内外的子元素样式没有隔离");
      }
      root.classList.remove("ui-kit");
      plain(root);
      component(nested);
      if (getComputedStyle(inner).display === "grid") throw Error("移除组件标记后子元素仍在继承工具类");
    } finally {
      parent.remove();
    }
  });
  const idle = await settings.evaluate(node => getComputedStyle(node).boxShadow);
  await settings.focus();
  await page.keyboard.press("Enter");
  await button("返回工作区").focus();
  await page.keyboard.press("Enter");
  await settings.waitFor();
  const focused = await settings.evaluate(async (node, idle) => {
    await Promise.all(node.getAnimations().filter(a => a.transitionProperty === "box-shadow").map(a => a.finished));
    const shadow = getComputedStyle(node).boxShadow;
    return node === document.activeElement && node.matches(":focus-visible") && shadow !== "none" && shadow !== idle;
  }, idle);
  if (!focused) throw Error("键盘返回工作区后设置按钮没有可见的焦点环");
  return "component-scope-e2e passed";
}
