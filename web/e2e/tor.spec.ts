import { expect, test } from "@playwright/test";
import { goto, signIn } from "./panel";

test("Tor setup keeps bridge addresses out of rechecks and manual commands", async ({ page }) => {
  // Never run an installation on the panel hosting this suite.
  const posts: (string | null)[] = [];
  let status = {
    state: "absent", mode: "", bootstrap: 0, webtunnel_supported: true,
    install_command: "manual", webtunnel_command: "prompt-for-bridges",
  };
  await page.route("**/api/servers/*/tor", (route) => {
    if (route.request().method() === "POST") {
      posts.push(route.request().postData());
      status = { ...status, state: "installing", bootstrap: 45 };
    }
    return route.fulfill({ json: status });
  });
  await signIn(page);
  await goto(page, "nodes");
  await page.locator('main button[title="Настройки"]').first().click();
  await page.getByRole("button", { name: "Доп. подключения", exact: true }).first().click();
  await page.locator('button[title="Добавить подключение"]').first().click();
  await page.getByText("VLESS", { exact: true }).last().click();
  await page.getByText("VLESS → Tor", { exact: true }).last().click();

  const button = (name: string) => page.getByRole("button", { name, exact: true }).last();
  const toggle = page.getByText("Подключаться к Tor через WebTunnel", { exact: true });
  await button("Сохранить").click();
  await expect(button("Сохранить без проверки Tor")).toBeVisible();
  await button("Отмена").click();
  await toggle.click();
  const input = page.getByLabel(/Мосты WebTunnel, по одному/);
  const setup = button("Настроить Tor с WebTunnel");
  await input.fill("SocksPort 0");
  await expect(setup).toBeDisabled();
  const bridge = `webtunnel [2001:db8::1]:443 ${"A".repeat(40)} url=https://example.org/test ver=0.0.7`;
  await input.fill(bridge);
  await setup.click();
  await button("Отмена").click();
  expect(posts).toHaveLength(0);
  await setup.click();
  await setup.click();
  await expect(page.getByText(/Подключение к Tor 45%/)).toBeVisible();
  expect(posts).toEqual([JSON.stringify({ bridges: bridge })]);

  status = { ...status, state: "ready", mode: "webtunnel", bootstrap: 100 };
  await button("Обновить").click();
  await expect(page.getByText("Заменить мосты WebTunnel")).toBeVisible();
  await expect(input).toHaveCount(0);
  const verify = button("Проверить выход Tor");
  await verify.click();
  await verify.click();
  await expect(page.getByText(/Подключение к Tor 45%/)).toBeVisible();
  expect(posts[1]).toBeNull();

  status = { ...status, state: "unsupported", mode: "", webtunnel_supported: false };
  await button("Обновить").click();
  await toggle.click();
  await expect(page.locator("details code").last()).toHaveText("prompt-for-bridges");
  await expect(setup).toHaveCount(0);
  expect(posts).toHaveLength(2);
});
