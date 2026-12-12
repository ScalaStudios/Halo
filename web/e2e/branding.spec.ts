import { expect, test } from "@playwright/test";
import { adminApi, devSession, halo, json, useSession } from "./support";

const accent = "#2563eb";
const css = `@import url("https://example.com/halo-e2e.css");
:root { --halo-e2e: applied; }
body { background-image: url("https://example.com/halo-e2e.png"); }`;

test("colours and custom CSS reach the sign-in page, and the CSP keeps CSS on Halo's origin", async ({ page, playwright }) => {
  const cookie = devSession("luna@example.com");
  const admin = await adminApi(playwright.request, cookie);
  const patch = async (data: object) => json(await admin.patch("/api/v1/settings", { data }));
  await page.goto(`${halo}/sign-in`);
  const passkey = page.getByRole("button", { name: "Continue with passkey" });
  await expect(passkey).toHaveCSS("background-color", "rgb(113, 50, 239)");
  await expect(passkey).toHaveCSS("color", "rgb(255, 255, 255)");
  await patch({ theme: { accent }, customCss: css, consoleBranding: false });
  try {
    const leaked: string[] = [];
    page.on("response", (response) => {
      if (new URL(response.url()).hostname === "example.com") leaked.push(response.url());
    });
    await page.addInitScript(() => {
      const blocked: string[] = [];
      Object.assign(window, { blocked });
      document.addEventListener("securitypolicyviolation", (event) => blocked.push(event.blockedURI));
    });
    const root = (property: string) => page.evaluate((name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim(), property);

    await page.goto(`${halo}/sign-in`);
    expect(await root("--color-ember")).toBe(accent);
    expect(await root("--halo-e2e")).toBe("applied");
    await expect(passkey).toHaveCSS("background-color", "rgb(37, 99, 235)");
    await expect
      .poll(() => page.evaluate(() => (window as unknown as { blocked: string[] }).blocked))
      .toEqual(expect.arrayContaining(["https://example.com/halo-e2e.css", "https://example.com/halo-e2e.png"]));
    expect(leaked).toEqual([]);

    await useSession(page.context(), cookie);
    await page.goto(`${halo}/admin`);
    expect(await root("--color-ember")).toBe("#7132ef");
    expect(await root("--color-canvas")).toBe("#101015");
    expect(await root("--color-surface")).toBe("#1b1b24");
    await expect(page.locator('a[aria-current="page"] svg').first()).toHaveCSS("color", "rgb(194, 159, 255)");
    await patch({ consoleBranding: true });
    await page.reload();
    expect(await root("--color-ember")).toBe(accent);

    await patch({ theme: { accent: "#ffdd55", background: "#ffffff", surface: "#f5f5fa", text: "#101015" } });
    await page.reload();
    expect(await root("--color-on-ember")).toBe("#101015");
    expect(await root("--color-link")).toBe("#5120bc");
    expect(await root("--color-danger")).toBe("#c92438");
    await expect(page.locator("html")).toHaveCSS("color-scheme", "light");
  } finally {
    await patch({ theme: { accent: "", background: "", surface: "", text: "" }, customCss: "", consoleBranding: false });
    await admin.dispose();
  }
});
