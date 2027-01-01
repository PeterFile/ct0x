async page => {
  const button = (name, root = page) => root.getByRole("button", { name, exact: true });
  const dialog = page.getByRole("dialog");
  const checkWidth = async width => {
    await page.setViewportSize({ width, height: 844 });
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
    const clipped = await page.evaluate(() => [document.documentElement, document.querySelector("#workspace-page"),
      document.querySelector(".remote-access"), document.querySelector(".remote-access-dialog")]
      .some(el => el && el.scrollWidth > el.clientWidth + 1));
    if (clipped) throw Error("设备设置超出可用宽度 " + width);
  };
  await button("继续配对").click();
  await dialog.getByText("测试手机", { exact: true }).waitFor();
  const approve = button("允许只读访问", dialog);
  if (await approve.isEnabled() || await button("仅查看", dialog).getAttribute("aria-pressed") !== "true") {
    throw Error("未核对身份时默认权限不正确");
  }
  await dialog.getByRole("checkbox", { name: "两端名称和指纹一致" }).check();
  await approve.click();
  await button("管理 测试手机").waitFor();
  if (await page.getByRole("switch", { name: "允许远程控制终端" }).count()) throw Error("只读配对不应允许终端控制");
  const list = page.getByRole("region", { name: "已配对设备" });
  await list.getByText("仅查看").waitFor();
  if (/[a-f0-9]{64}|127\.0\.0\.1|STUN/.test(await page.locator(".remote-access").innerText())) throw Error("设备页显示技术标识");
  for (const width of [1440, 1200, 900, 390, 1440]) {
    await checkWidth(width);
    if (width === 1440 || width === 390) await page.screenshot({ path: "devices-" + width + ".png" });
  }
  const manage = button("管理 测试手机");
  await manage.click();
  await page.getByRole("menuitem", { name: "移除设备" }).click();
  await dialog.getByText(/已有的副本不会被删除/).waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  if (!await manage.evaluate(el => el === document.activeElement)) throw Error("取消移除后焦点未返回设备");
  await manage.click();
  await page.getByRole("menuitem", { name: "重新配对并修改权限" }).click();
  await button("撤销并重新配对", dialog).click();
  await button("生成一次性二维码", dialog).click();
  const qr = dialog.getByRole("img", { name: "设备配对二维码" });
  await qr.waitFor();
  if (!await qr.evaluate(img => img.naturalWidth > 0)) throw Error("邀请二维码无法读取");
  await checkWidth(390);
  await button("取消邀请", dialog).click();
  await dialog.waitFor({ state: "hidden" });
  await button("添加设备").waitFor();
  if (await manage.count() || await button("继续配对").count()) throw Error("已撤销设备或已取消邀请仍然存在");
  return "devices-e2e passed";
}
