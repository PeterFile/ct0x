async entry => {
  const page = await entry.context().browser().newPage({ hasTouch: true, viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  page.on("console", msg => { if (msg.type() === "error") errors.push(msg.text()); });
  const orders = "核对交付数量";
  const returns = "收集退货原因";
  const report = "汇总本周发货与退货情况";
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const details = page.getByRole("region", { name: "任务详情" });
  const trigger = button("任务依赖图", details);
  const graph = page.getByRole("dialog", { name: "任务依赖图" });
  const nodeLabel = title => "选择任务 " + title;
  const node = title => button(nodeLabel(title), graph);
  const progress = graph.getByRole("progressbar", { name: "前置任务进度" });
  const assertProgress = async (done) => {
    await progress.waitFor();
    if (await progress.getAttribute("aria-valuetext") !== `已完成 ${done} / 2` ||
        Number(await progress.getAttribute("aria-valuenow")) !== done * 50) {
      throw Error("前置任务进度与实际完成状态不符");
    }
  };
  const check = title => graph.getByRole("checkbox", { name: title, exact: true });
  const finish = async stage => {
    const response = await page.request.post(new URL("/__fixture/finish/" + stage, page.url()).href);
    if (response.status() !== 204) throw Error("放行前置任务失败 " + stage);
  };
  try {
    await page.goto(entry.url());
    await button("项目").click();
    await button("群").click();
    await button("频道侧栏").click();
    await button("新建任务").click();
    await page.getByRole("textbox", { name: "任务目标", exact: true }).fill(report);
    await page.getByText("前置任务", { exact: true }).click();
    await page.getByRole("checkbox", { name: orders, exact: true }).check();
    await button("创建并等待前置").click();
    await details.getByRole("heading", { name: report }).waitFor();
    await details.locator(".task-byline").getByText("等待前置", { exact: true }).waitFor();
    await trigger.press("Enter");
    await check(orders).waitFor();
    if (!await check(orders).isChecked() || await check(returns).isChecked()) throw Error("新建任务前置选择错误");
    await check(returns).press("Space");
    if (!await node(report).isDisabled()) throw Error("编辑时不能切换任务");
    await button("保存依赖", graph).press("Enter");
    await page.getByText("依赖已保存", { exact: true }).waitFor();
    await page.keyboard.press("Escape");
    await graph.waitFor({ state: "hidden" });
    if (!await trigger.evaluate(el => el === document.activeElement)) throw Error("关闭依赖图后没有返回打开按钮");
    await trigger.click();
    await node(orders).filter({ hasText: "进行中" }).waitFor();
    await node(returns).filter({ hasText: "进行中" }).waitFor();
    if (!await check(orders).isChecked() || !await check(returns).isChecked()) throw Error("保存后重新打开丢失了前置任务");
    await assertProgress(0);
    const disclosure = graph.locator("summary").filter({ hasText: "前置任务进度" });
    await disclosure.press("Space");
    await progress.waitFor({ state: "hidden" });
    if (!await disclosure.evaluate(el => el === document.activeElement)) throw Error("折叠进度后焦点丢失");
    await disclosure.press("Enter");
    await assertProgress(0);
    const canvas = graph.getByRole("group", { name: "任务关系，箭头从前置任务指向下游任务" });
    const assertEdges = async () => {
      const { edges, sources, target } = await canvas.evaluate((root, names) => {
        const buttons = Array.from(root.querySelectorAll("button"));
        const [first, second, target] = names.map(name => {
          const matches = buttons.filter(button => button.getAttribute("aria-label") === name);
          if (matches.length !== 1) throw Error("任务图节点缺失或重复");
          const { x, y, width, height } = matches[0].getBoundingClientRect();
          if (!width || !height) throw Error("任务图节点不可见");
          return { x, y, width, height };
        });
        const edges = Array.from(root.querySelectorAll("svg > path[marker-end]"), path => {
          const matrix = path.getScreenCTM();
          const start = path.getPointAtLength(0).matrixTransform(matrix);
          const end = path.getPointAtLength(path.getTotalLength()).matrixTransform(matrix);
          return { x1: start.x, y1: start.y, x2: end.x, y2: end.y };
        });
        return { edges, sources: [first, second], target };
      }, [orders, returns, report].map(nodeLabel));
      sources.sort((a, b) => a.y - b.y);
      edges.sort((a, b) => a.y1 - b.y1);
      if (edges.length !== 2 || edges[0].y1 >= edges[1].y1 || edges[0].y2 >= edges[1].y2 ||
          edges.some(({ x1, x2, y1, y2 }, i) => x1 >= x2 || Math.abs(x1 - sources[i].x - sources[i].width) > 1 ||
            Math.abs(y1 - sources[i].y - sources[i].height / 2) > 1 || Math.abs(x2 - target.x) > 4 ||
            y2 <= target.y || y2 >= target.y + target.height)) {
        throw Error("两项前置汇入同一节点时箭头没有按位置排列");
      }
    };
    await assertEdges();
    for (const width of [1440, 1200, 900, 390, 1440]) {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await node(report).filter({ hasText: "等待前置" }).waitFor();
      if (await graph.evaluate(el => document.documentElement.scrollWidth > innerWidth || el.getBoundingClientRect().right > innerWidth || el.getBoundingClientRect().left < 0)) {
        throw Error("任务依赖图横向溢出 " + width);
      }
      if (await node(report).locator(":scope > span").evaluate(el => el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight + 1)) {
        throw Error("图中两行内能放下的标题被裁切 " + width);
      }
      if (width === 390) {
        await node(returns).tap();
        await graph.getByRole("button", { name: "选择任务 " + returns, pressed: true }).waitFor();
        await node(report).tap();
        await graph.getByRole("button", { name: "选择任务 " + report, pressed: true }).waitFor();
        await check(returns).waitFor();
        if (await canvas.evaluate(el => {
          const box = el.getBoundingClientRect();
          return el.scrollWidth > el.clientWidth || [...el.querySelectorAll("button")].some(button => {
            const node = button.getBoundingClientRect();
            return node.left < box.left || node.right > box.right ||
              [...button.querySelectorAll("span, small")].some(text => text.scrollWidth > text.clientWidth || text.scrollHeight > text.clientHeight + 1);
          });
        })) throw Error("窄屏双列任务图没有同时显示全部节点、标题和状态");
        await assertEdges();
        await page.screenshot({ path: "graph-mobile.png" });
      }
    }
    await page.screenshot({ path: "graph-desktop.png" });
    await finish("orders");
    await node(orders).filter({ hasText: "已完成" }).waitFor();
    await node(returns).filter({ hasText: "进行中" }).waitFor();
    await node(report).filter({ hasText: "等待前置" }).waitFor();
    await assertProgress(1);
    await page.screenshot({ path: "graph-waiting.png" });
    await finish("returns");
    await node(returns).filter({ hasText: "已完成" }).waitFor();
    await node(report).filter({ hasText: "已完成" }).waitFor();
    await assertProgress(2);
    await page.screenshot({ path: "graph-progress-completed.png" });
    await button("关闭任务依赖图", graph).click();
    await details.locator(".task-byline").getByText("已完成", { exact: true }).waitFor();
    await page.screenshot({ path: "graph-completed.png" });
    if (errors.length) throw Error(errors.join("\n"));
    return "task-graph-e2e passed";
  } catch (error) {
    await page.screenshot({ path: "graph-error.png" });
    throw Error(String(error) + "\n" + await page.locator("body").innerText());
  } finally {
    await page.close();
  }
}
