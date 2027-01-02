import { expect, type Locator, type Page } from "@playwright/test";
import { createAccount, type Account } from "./accounts.ts";
import { fillLogin } from "./login.ts";
import { openPage } from "./pages.ts";
import { rememberSecrets } from "./secrets.ts";
import { applyLimit } from "./settings-api.ts";
import { system } from "./system.ts";

export const adminUi = `https://${system.adminHost}`;

/** Opens the login page of the admin UI and goes on to the identity provider. */
export async function startLogin(page: Page): Promise<void> {
  await openPage(page, `${adminUi}/login`);
  const button = page.getByRole("button", { name: "Log in" });
  await expect(button).toBeVisible();
  await button.click();
}

/** Logs an administrator in. The login ends at the list of domains. */
export async function logIn(page: Page, account: Account): Promise<void> {
  await startLogin(page);
  await fillLogin(page, account);
  await expect(page).toHaveURL(`${adminUi}/domains`);
  // The cookies of the admin UI and of the provider.
  const cookies = await page.context().cookies();
  await rememberSecrets(...cookies.map(({ value }) => value).filter((value) => value.length >= 16));
}

/** Logs a new administrator in. */
export async function logInNewAdministrator(page: Page): Promise<Account> {
  const account = await createAccount({ administrator: true });
  await logIn(page, account);
  return account;
}

export function logOutButton(page: Page): Locator {
  return page.getByRole("button", { name: "Log out" });
}

type FieldName = "Domain" | "Next hop";

export function field(page: Page, name: FieldName): Locator {
  return page.getByRole("textbox", { name, exact: true });
}

/** One radio button of the control for the spam level. */
export function spamLevel(page: Page, level: 1 | 5 | 10): Locator {
  return page.getByRole("radiogroup", { name: "Spam level" }).getByRole("radio", { name: new RegExp(`^${level}\\b`, "u") });
}

/** Fills the form for a new domain. The spam level keeps its value 5. */
export async function openNewDomain(page: Page, domain: string, nextHop: string): Promise<void> {
  await openPage(page, `${adminUi}/domains/new`);
  await field(page, "Domain").fill(domain);
  await field(page, "Next hop").fill(nextHop);
}

export async function openDomain(page: Page, domain: string): Promise<void> {
  await openPage(page, `${adminUi}/domains/${domain}`);
}

/** Sends the form with the Enter key, because no document names its button. */
export async function save(page: Page): Promise<void> {
  await field(page, "Next hop").press("Enter");
}

/** The element with the word of the result. A screen reader announces each change in it (FR-014). */
export function resultOf(page: Page): Locator {
  return page.getByRole("status").filter({ hasText: /\b(?:waiting|applied|failed)\b/u });
}

/** The smallest element with the word of a result, and nothing else than its icon. */
function wordOf(place: Locator): Locator {
  return place.getByText(/^\P{L}*(?:waiting|applied in part|applied|failed)$/u);
}

/** The exact word after the icon: "applied in part" is not "applied". */
function exactly(result: "applied" | "failed"): RegExp {
  return new RegExp(`^\\P{L}*${result}$`, "u");
}

/** Waits until the result in an element is exactly this word. */
export async function expectWord(place: Locator, result: "applied" | "failed", options: { readonly timeout?: number } = {}): Promise<void> {
  await expect(wordOf(place)).toHaveText(exactly(result), options);
}

/** Saves the form of a valid change. It shows "waiting" at first (FR-027), then the result in time (FR-051). */
export async function saveAndWait(page: Page, domain: string, result: "applied" | "failed"): Promise<void> {
  const saved = Date.now();
  await save(page);
  await expectChangePage(page, domain);
  await expectResult(page, result, saved);
}

/** The page of a change that was saved a moment ago. */
export async function expectChangePage(page: Page, domain: string): Promise<void> {
  await expect(page).toHaveURL((url) => url.href.startsWith(`${adminUi}/domains/${domain}/changes/`));
  await expect(resultOf(page)).toContainText("waiting");
}

export async function expectResult(page: Page, result: "applied" | "failed", saved: number): Promise<void> {
  await expect
    .poll(async () => await wordOf(resultOf(page)).textContent(), {
      message: `"${result}" within 5 seconds after the save (FR-051, SC-011)`,
      intervals: [100],
      timeout: Math.max(1, applyLimit - (Date.now() - saved)),
    })
    .toMatch(exactly(result));
}

/** The entry of a domain in the list. */
export async function openEntry(page: Page, domain: string): Promise<Locator> {
  await openPage(page, `${adminUi}/domains`);
  return page.getByRole("row").filter({ hasText: domain });
}

/** Contract of the admin UI: the fields with a wrong value have `aria-invalid`, and their message is in `aria-describedby`. */
export async function expectWrong(page: Page, name: FieldName, help: string): Promise<void> {
  const input = field(page, name);
  await expect(input).toHaveAttribute("aria-invalid", "true");
  const texts = await input.evaluate((element) =>
    (element.getAttribute("aria-describedby") ?? "")
      .split(/\s+/u)
      .map((id) => document.querySelector(`[id="${CSS.escape(id)}"]`))
      .filter((part) => part?.checkVisibility() === true)
      .map((part) => part?.textContent.trim() ?? ""),
  );
  const messages = texts.filter((text) => text !== "" && !help.includes(text));
  expect(messages.join(" "), `${name}: a visible message next to the help text`).not.toBe("");
}

/** Contract of the admin UI: the focus goes to a summary above the form. It names the field (FR-013, Q-126). */
export async function expectSummary(page: Page, ...names: string[]): Promise<void> {
  const summary = page.locator(":focus");
  for (const name of names) {
    // oxlint-disable-next-line no-await-in-loop -- one check after the other gives one clear message.
    await expect(summary).toContainText(name);
  }
  const above = await field(page, "Next hop").evaluate((input: HTMLInputElement) => {
    const focused = document.activeElement;
    const form = input.form;
    return focused !== null && form !== null && focused.getBoundingClientRect().top < form.getBoundingClientRect().top;
  });
  expect(above, "the summary is above the form").toBe(true);
}

/** The help text of a field in a new form. */
export async function helpOf(page: Page, name: FieldName): Promise<string> {
  await openPage(page, `${adminUi}/domains/new`);
  return await field(page, name).evaluate((element) =>
    (element.getAttribute("aria-describedby") ?? "")
      .split(/\s+/u)
      .map((id) => document.querySelector(`[id="${CSS.escape(id)}"]`)?.textContent.trim() ?? "")
      .join(" "),
  );
}
