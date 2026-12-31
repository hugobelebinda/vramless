// Renders assets/og-image.png (the link preview) from og-image.html. Run it after changing the card.
//   node tools/og-image.mjs        (CHROME=1 uses the installed Chrome, INTER=<file.woff2> an Inter that isn't installed)
import { chromium } from "playwright";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const browser = await chromium.launch(process.env.CHROME ? { channel: "chrome" } : {});
const page = await browser.newPage({ viewport: { width: 1200, height: 630 } });
await page.goto("file://" + join(here, "og-image.html"));
if (process.env.INTER) await page.addStyleTag({ content: `@font-face { font-family: "Inter Variable"; font-weight: 100 900; src: url(data:font/woff2;base64,${readFileSync(process.env.INTER).toString("base64")}); }` });
await page.evaluate(() => document.fonts.ready);
await page.screenshot({ path: join(here, "..", "assets", "og-image.png") });
await browser.close();
console.log("wrote assets/og-image.png");
