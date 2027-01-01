async page => {
  const button = name => page.getByRole("button", { name, exact: true });
  const screen = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
  };
  await screen(1440);
  await button("工作区设置").click();
  const url = page.url();
  const trigger = button("关于与帮助");
  const dialog = page.getByRole("dialog", { name: "关于与帮助" });
  for (const width of [1440, 1200, 900, 390, 1440]) {
    await screen(width);
    if (width === 390) await page.locator(".settings-switch").click();
    await trigger.press("Enter");
    await dialog.waitFor();
    if (await dialog.evaluate(el => el.scrollWidth > el.clientWidth + 1 || el.getBoundingClientRect().width > innerWidth)) {
      throw Error("帮助弹窗横向溢出 " + width);
    }
    if (width === 390) {
      const pending = page.waitForEvent("download");
      await button("导出诊断日志").click();
      const file = await pending;
      if (file.suggestedFilename() !== "ct0x-diagnostics.json") throw Error("未下载诊断文件");
      let report = "";
      for await (const chunk of await file.createReadStream()) report += chunk;
      const entries = JSON.parse(report);
      if (!Array.isArray(entries) || entries.length > 100 || entries.some(entry =>
        Object.keys(entry).length !== 2 || !Number.isSafeInteger(entry.at) ||
        !/^(?:stream\.(offline|restored)|write\.(pending|confirmed|failed|unreadable)|execution\.(unknown|confirmed|failed)|files\.changed)$/.test(entry.event))) {
        throw Error("导出含时间或事件类别以外的内容");
      }
    }
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    if (page.url() !== url || !await trigger.evaluate(el => document.activeElement === el)) throw Error("退出帮助未回到原入口");
  }
  return "about-help-e2e passed";
}
