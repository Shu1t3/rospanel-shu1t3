import { expect, test } from "@playwright/test";
import { goto, signIn } from "./panel";

test("owner can verify the latest local backup without changing live data", async ({ page }) => {
  const calls: string[] = [];
  let count = 0;
  await page.route("**/api/backup/status", (route) =>
    route.fulfill({ json: {
      total_local_backups: count,
      last_backup_at: count ? "2026-01-02T03:04:05Z" : undefined,
      rpo_seconds: count ? 3660 : -1,
    } }),
  );
  await page.route("**/api/backup/trial-restore", (route) => {
    calls.push(route.request().method());
    const valid = calls.length > 1;
    return route.fulfill({ json: {
      tested_at: new Date().toISOString(), valid, users_count: 7, domain: "example.org",
      error: valid ? undefined : "integrity failure",
    } });
  });
  await signIn(page);
  await goto(page, "overview");
  await expect(page.getByRole("button", { name: "Переезд мастера" })).toHaveCount(0);
  const backups = page.getByRole("button", { name: "Бэкапы", exact: true });
  const trial = page.getByRole("button", { name: "Пробное восстановление в песочнице" });
  await backups.click();
  await expect(page.getByText("Всего локальных копий · 0")).toBeVisible();
  await expect(trial).toHaveCount(0);
  await page.keyboard.press("Escape");

  count = 1;
  await backups.click();
  await expect(page.getByText(/Последняя копия.*1 ч 1 м/)).toBeVisible();
  await trial.click();
  await expect(page.getByText("integrity failure")).toBeVisible();
  await trial.click();
  await expect(page.getByText(/Тестовое восстановление успешно/)).toBeVisible();
  await expect(page.getByText("integrity failure")).toHaveCount(0);
  expect(calls).toEqual(["POST", "POST"]);
});
