import { expect, type Page, test } from "@playwright/test";
import type { TorStatus } from "../src/api";
import { goto, signIn } from "./panel";

async function openTor(page: Page) {
  await signIn(page);
  await goto(page, "nodes");
  await page.locator('main button[title="Настройки"]').first().click();
  await page.getByRole("button", { name: "Доп. подключения", exact: true }).first().click();
  await page.locator('button[title="Добавить подключение"]').first().click();
  await page.getByText("VLESS", { exact: true }).last().click();
  await page.getByText("VLESS → Tor", { exact: true }).last().click();
}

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
  await openTor(page);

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
  await expect(button("Диагностика Tor")).toHaveCount(0);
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

test("Tor diagnostics show a paused installer, check configured bridges and never send a draft", async ({ page }) => {
  const posts: unknown[] = [];
  let status: TorStatus = {
    state: "running", mode: "webtunnel", webtunnel_supported: true,
    install_command: "manual", webtunnel_command: "replace-bridges",
    diagnostics_supported: true, lock_pid: 1234, lock_paused: true,
  };
  await page.route("**/api/servers/*/tor", (route) => {
    if (route.request().method() === "POST") {
      const body = route.request().postDataJSON();
      posts.push(body);
      status = body?.diagnose ? { ...status, diagnosing: true } :
        { ...status, state: "pending", diagnostics: undefined };
    }
    return route.fulfill({ json: status });
  });
  await openTor(page);
  const button = (name: string) => page.getByRole("button", { name, exact: true }).last();
  await expect(page.getByText(/Установщик приостановлен.*1234/)).toBeVisible();
  await expect(button("Проверить выход Tor")).toBeDisabled();
  await page.getByText("Заменить мосты WebTunnel", { exact: true }).click();
  const input = page.getByLabel(/Мосты WebTunnel, по одному/);
  const bridge = `webtunnel [2001:db8::1]:443 ${"B".repeat(40)} url=https://example.org/private ver=0.0.7`;
  await input.fill(bridge);
  const replace = button("Применить новые мосты");
  await expect(replace).toBeDisabled();
  await button("Диагностика Tor").click();
  await expect(page.getByText("Идёт диагностика Tor…")).toBeVisible();
  expect(posts).toEqual([{ diagnose: true }]);
  status = {
    ...status, state: "ready", lock_pid: undefined, lock_paused: false, diagnosing: false,
    diagnostics: {
      checked_at: Math.floor(Date.now() / 1000), bootstrap: 100, apparmor: "mountinfo",
      bridges: [{ state: "tls_timeout" }, { state: "ok", latency_ms: 88 }],
      exit: "ok", exit_ip: "192.0.2.55", latency_ms: 123,
    },
  };
  // No manual refresh. The next status poll must deliver the result.
  await expect(page.getByText("192.0.2.55")).toBeVisible();
  await expect(page.getByText(/IP выхода Tor.*123 мс/)).toBeVisible();
  await expect(page.getByText(/TLS · Время ожидания истекло/)).toBeVisible();
  await expect(page.getByText(/TLS доступен · 88 мс/)).toBeVisible();
  await expect(page.getByText(/AppArmor запретил чтение mountinfo/)).toBeVisible();
  await expect(page.getByText(/Подключение к Tor 100%/)).toBeVisible();
  await page.setViewportSize({ width: 390, height: 900 });
  const result = page.locator('[aria-live="polite"]').filter({ hasText: "192.0.2.55" }).last();
  expect(await result.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  await expect(input).toHaveValue(bridge);
  await expect(page.locator("details code").first()).toHaveText("replace-bridges");
  await replace.click();
  await replace.click();
  await expect(input).toHaveCount(0);
  expect(posts).toEqual([{ diagnose: true }, { bridges: bridge, replace_only: true }]);
});

test("Tor service and bootstrap do not certify an expired exit check", async ({ page }) => {
  const expired = Math.floor(Date.now() / 1000) - 601;
  let status: TorStatus = {
    state: "ready", verified_at: expired, mode: "direct", bootstrap: 100,
    webtunnel_supported: true, install_command: "manual", webtunnel_command: "bridges",
    diagnostics_supported: true,
    diagnostics: { checked_at: expired, exit: "ok", exit_ip: "192.0.2.42" },
  };
  await page.route("**/api/servers/*/tor", (route) => route.fulfill({ json: status }));
  await openTor(page);

  const button = (name: string) => page.getByRole("button", { name, exact: true }).last();
  const verified = page.getByText("Выход через Tor подтверждён.", { exact: true });
  await expect(page.getByText("Tor запущен.", { exact: true })).toBeVisible();
  await expect(page.getByText(/Подключение к Tor 100%/)).toBeVisible();
  await expect(verified).toHaveCount(0);
  await expect(page.getByText("192.0.2.42")).toHaveCount(0);
  await button("Сохранить").click();
  await expect(button("Сохранить без проверки Tor")).toBeVisible();
  await button("Отмена").click();

  status = { ...status, verified_at: Math.floor(Date.now() / 1000), diagnostics: undefined };
  await button("Обновить").click();
  await expect(verified).toBeVisible();
  status = { ...status, state: "stopped" };
  await button("Обновить").click();
  await expect(page.getByText("Tor остановлен.", { exact: true })).toBeVisible();
  await expect(verified).toHaveCount(0);
  await expect(page.getByText(/Подключение к Tor 100%/)).toHaveCount(0);

  // Older agents have no timestamp and do not support diagnostics.
  status = { ...status, state: "ready", verified_at: undefined, diagnostics_supported: false };
  await button("Обновить").click();
  await expect(verified).toBeVisible();
  await expect(button("Диагностика Tor")).toHaveCount(0);
});

test("WebTunnel refreshes open connections separately from bridge history", async ({ page }) => {
  const now = Math.floor(Date.now() / 1000);
  const recent = {
    available: true, in_use: [1, 3], active: 2, last_used_at: now - 60, switched_at: now - 120,
    failures: [
      { bridge: 2, at: now - 30, reason: "disconnected" as const },
      { bridge: 1, at: now - 180, reason: "failed" as const },
    ],
  };
  let status: TorStatus = {
    state: "running", mode: "webtunnel", webtunnel_supported: true,
    install_command: "manual", webtunnel_command: "bridges", bridge_activity: recent,
  };
  await page.route("**/api/servers/*/tor", (route) => route.fulfill({ json: status }));
  await openTor(page);
  const refresh = () => page.getByRole("button", { name: "Обновить", exact: true }).last().click();
  const current = page.getByText("Мосты с открытыми соединениями · 1, 3", { exact: true });
  const idle = page.getByText("Сейчас открытых соединений через мосты не видно.");
  await expect(current).toBeVisible();
  const last = page.getByText(/Последнее успешное соединение через мост 2/);
  const switched = page.getByText(/Последняя смена моста/);
  const history = page.locator("details").filter({ hasText: "Недавние сбои мостов" });
  await expect(last).toBeVisible();
  await expect(switched).toBeVisible();
  await expect(page.getByText("Выход через Tor подтверждён.", { exact: true })).toHaveCount(0);
  await expect(history.locator("li").first()).toBeHidden();
  await history.locator("summary").click();
  await expect(history.locator("li")).toHaveText([/Мост 2 · Соединение прервано/, /Мост 1 · Не удалось подключиться/]);
  await page.setViewportSize({ width: 390, height: 900 });
  expect(await history.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);

  // No click here. The regular 15 s poll should update activity even with the history open.
  status = { ...status, bridge_activity: { ...recent, in_use: [] } };
  await expect(idle).toBeVisible({ timeout: 22_000 });
  await expect(current).toHaveCount(0);
  await expect(last).toBeVisible();
  await expect(history.locator("li").first()).toBeVisible();

  status = { ...status, bridge_activity: { ...recent, available: false } };
  await refresh();
  await expect(page.getByText("Данные о соединениях через мосты недоступны.")).toBeVisible();
  await expect(idle).toHaveCount(0);
  await expect(current).toHaveCount(0);
  await expect(last).toHaveCount(0);
  await expect(switched).toHaveCount(0);
  await expect(history).toHaveCount(0);

  status = { ...status, bridge_activity: { ...recent, in_use: undefined } };
  await refresh();
  await expect(idle).toBeVisible();
  status = { ...status, bridge_activity: { available: true } };
  await refresh();
  const empty = page.getByText("Успешных соединений через мосты пока нет.");
  await expect(empty).toBeVisible();
  status = { ...status, bridge_activity: undefined };
  await refresh();
  await expect(empty).toHaveCount(0);
  status = { ...status, mode: "direct", bridge_activity: recent };
  await refresh();
  await expect(page.getByText("Заменить мосты WebTunnel", { exact: true })).toHaveCount(0);
  await expect(last).toHaveCount(0);
  await expect(history).toHaveCount(0);
});
