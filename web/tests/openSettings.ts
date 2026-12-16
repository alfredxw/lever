import type { Page } from "@playwright/test";

export async function openSettings(page: Page) {
  const nav = page.getByRole("navigation", {
    name: /^(主导航|Main navigation)$/,
  });
  await nav.locator(".navigation-account-trigger").click();
  await page.getByRole("button", { name: /^(设置|Settings)$/ }).click();
}
