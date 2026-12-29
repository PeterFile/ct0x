async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const size = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  };
  const dialog = page.getByRole("region", { name: "工作区设置" });
  const nav = dialog.getByRole("navigation", { name: "工作区导航" });
  const section = dialog.locator("#workspace-page");
  const query = nav.getByRole("searchbox", { name: "查找设置项" });
  const switcher = dialog.locator(".settings-switch");
  const skip = dialog.getByRole("link", { name: "跳到当前内容", exact: true });
  const focused = async node => {
    if (!await node.evaluate(el => el === document.activeElement)) throw Error("焦点未返回原入口");
  };
  await size(1500);
  await button("工作区设置").click();
  const url = page.url();
  await button("返回工作区", dialog).press("Shift+Tab");
  await focused(skip);
  await page.keyboard.press("Enter");
  await focused(section);
  if (page.url() !== url) throw Error("跳转到正文不应生成导航地址");
  const provider = dialog.getByRole("searchbox", { name: "搜索服务商" });
  await provider.fill("Codex");
  await query.fill("不存在的栏目");
  await query.press("Enter");
  await button("清除筛选", nav).click();
  await focused(query);
  if (await provider.inputValue() !== "Codex") throw Error("导航搜索改变了当前页面的筛选");
  await query.fill("运行");
  if (!(await query.boundingBox())?.width) throw Error("清除按钮挤占设置搜索框");
  await button("清除", nav).click();
  await focused(query);
  if (await query.inputValue()) throw Error("未清除设置搜索词");
  await query.fill("运行");
  await query.dispatchEvent("keydown", { key: "Enter", isComposing: true });
  if (await query.inputValue() !== "运行" || !await provider.isVisible()) throw Error("输入法确认提前打开栏目");
  await query.press("Enter");
  await section.getByRole("region", { name: "运行列表" }).waitFor();
  await focused(section);
  for (const [name, label] of [["Agent 运行日志", "运行"], ["技能库", "技能"]]) {
    const fullWidthDetail = label === "技能";
    await size(1500);
    await button(name, nav).click();
    const list = section.getByRole("region", { name: label + "列表" });
    const first = list.locator(".ops-pick button").first();
    if (fullWidthDetail) {
      await dialog.locator("header strong").filter({ hasText: "技能库" }).first().waitFor();
      if (await list.getByText("在哪里新建草稿").count()) throw Error("技能库仍显示多余的草稿问答盒");
      const search = list.getByRole("searchbox", { name: "搜索技能" });
      await search.fill("整理");
      await search.press("Enter");
    }
    await first.click();
    const detail = section.getByRole("region", { name: label + "详情" });
    const back = button(fullWidthDetail ? "返回技能库" : "返回" + label + "列表", detail);
    await detail.waitFor();
    if (!fullWidthDetail) {
      await section.evaluate(root => {
        const frames = [];
        const read = () => {
          if (innerWidth === 896 && !root.inert) {
            const split = root.querySelector('.ops-split[data-selected="true"]');
            if (split) frames.push({
              width: split.closest(".ops").getBoundingClientRect().width,
              list: !!split.querySelector(".ops-index")?.getClientRects().length,
              back: !!split.querySelector(".ops-return")?.getClientRects().length,
            });
          }
          frame = requestAnimationFrame(read);
        };
        let frame = requestAnimationFrame(read);
        root.finishSettingsCheck = () => {
          cancelAnimationFrame(frame);
          return frames;
        };
      });
    }
    for (const width of [1500, 1120, 1024, 896, 704, 703, 390, 896]) {
      await size(width);
      if (fullWidthDetail) {
        if (await list.isVisible() || !await back.isVisible()) throw Error("技能详情应全宽显示并提供返回技能库 " + width);
      } else {
        if (await list.isVisible() === await back.isVisible()) throw Error(label + "列表和返回入口不互补 " + width);
        if (await list.isVisible() !== await button("收起详情", detail).isVisible()) throw Error(label + "宽栏没有单独收起操作 " + width);
      }
      if (await detail.evaluate(el => el.scrollWidth > el.clientWidth + 1)) throw Error(label + "详情越界 " + width);
      if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth)) throw Error("页面横向溢出");
      if (width === 390) {
        await switcher.press("Enter");
        await button("预设模板", nav).waitFor();
        await query.fill("无匹配");
        if (!(await query.boundingBox())?.width) throw Error("清除按钮挤占窄屏设置搜索框");
        await query.press("Escape");
        if (await query.inputValue() || !await nav.isVisible()) throw Error("清词关闭了栏目列表");
        await page.keyboard.press("Escape");
        await nav.waitFor({ state: "hidden" });
        await focused(switcher);
        await detail.waitFor();
        await switcher.press("Enter");
        await query.fill("服务");
        await query.press("Shift+Tab");
        await page.keyboard.press("Shift+Tab");
        await page.keyboard.press("Shift+Tab");
        await focused(skip);
        const currentUrl = page.url();
        await page.keyboard.press("Enter");
        await nav.waitFor({ state: "hidden" });
        await focused(section);
        if (page.url() !== currentUrl || !await detail.isVisible()) throw Error("跳过导航没有保留当前详情");
      }
    }
    if (!fullWidthDetail) {
      const frames = await section.evaluate(root => root.finishSettingsCheck());
      if (!frames.length || frames.some(frame => frame.list || !frame.back || Math.abs(frame.width - frames[0].width) > 1)) {
        throw Error(label + "从单栏返回时导航占位不稳定 " + JSON.stringify(frames));
      }
    }
    await back.press("Enter");
    await focused(first);
    if (fullWidthDetail && await list.getByRole("searchbox", { name: "搜索技能" }).inputValue() !== "整理") throw Error("返回丢失查询");
  }
  await size(390);
  for (const name of ["预设模板", "服务商"]) {
    await switcher.click();
    await button(name, nav).click();
    await nav.waitFor({ state: "hidden" });
    if ((await switcher.innerText()).trim() !== name) throw Error("未进入" + name);
  }
  await button("返回工作区", dialog).click();
  await dialog.waitFor({ state: "hidden" });
  await size(1500);
  await button("工作区设置").click();
  await page.reload();
  await section.waitFor();
  await focused(section);
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await button("工作区设置").click();
  await query.focus();
  await dialog.locator(":scope > header").click();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  return "设置搜索、输入法、两类局部返回、焦点与栏目切换通过";
}
