// oxlint-disable max-lines -- one part of the acceptance tests is one file.
import { randomUUID } from "node:crypto";
import { expect, test, type Page, type Route } from "@playwright/test";
import { faultsOf } from "./lib/accessibility.ts";
import { createAccount, createSecondTemporaryAccount, provider, removeAccount } from "./lib/accounts.ts";
import {
  adminUi,
  expectChangePage,
  expectResult,
  expectWord,
  field,
  logInNewAdministrator,
  logOutButton,
  openDomain,
  openNewDomain,
  resultOf,
  save,
  saveAndWait,
  spamLevel,
  startLogin,
} from "./lib/admin-ui.ts";
import { apiToken, authorizationUrl, fillCode, fillLogin, fillPassword } from "./lib/login.ts";
import { openPage, reloadPage } from "./lib/pages.ts";
import { administratorApi, type SettingsApi } from "./lib/settings-api.ts";
import { system } from "./lib/system.ts";

// Each test scans its pages in light and dark mode, at 1280 and at 320 pixels. The states of a failed change need a
// disk fault, so failed-apply.spec.ts scans them.
test.beforeEach(() => {
  test.setTimeout(90_000);
});

const valid = { nextHop: "next-hop-1.f2.test:1025", spamLevel: 5 } as const;

function newDomain(): string {
  return `w-${randomUUID().slice(0, 13)}.example`;
}

/** Scans the open page. The test goes on after a fault, so that it reports the faults of each page. */
async function check(page: Page, state: string): Promise<void> {
  // FR-015: the page tells screen readers that it is in English.
  await expect.soft(page.locator("html"), state).toHaveAttribute("lang", /^en(?:-|$)/u);
  expect.soft(await faultsOf(page), state).toEqual([]);
}

async function withDomain(): Promise<{ api: SettingsApi; domain: string }> {
  const api = await administratorApi();
  const domain = newDomain();
  void await api.apply(domain, valid);
  return { api, domain };
}

test("login page of the admin UI (FR-015, FR-016, Q-16)", async ({ page }) => {
  await openPage(page, `${adminUi}/login`);
  await expect(page.getByRole("button", { name: "Log in" })).toBeVisible();
  await check(page, "login page");

  // The same page after the end of a session.
  void await logInNewAdministrator(page);
  const other = await page.context().newPage();
  await openPage(other, `${adminUi}/domains`);
  await logOutButton(other).click();
  await expect(logOutButton(other)).toBeHidden();
  await reloadPage(page);
  await expect(page.getByRole("button", { name: "Log in" })).toBeVisible();
  await check(page, "login page after the end of a session");
});

test("page that goes on to the provider (FR-015, FR-016, Q-16)", async ({ page }) => {
  // The page goes on at once. Without this header, it stays for the scan.
  void await page.route(`${adminUi}/login`, async (route) => {
    if (route.request().method() !== "POST") {
      await route.continue();
      return;
    }
    // The browser adds this header after the route, and without it the admin UI rejects the form.
    const sent = { ...route.request().headers(), origin: adminUi };
    const answer = await route.fetch({ headers: sent, maxRedirects: 0 });
    expect(answer.status()).toBe(200);
    const { refresh, ...headers } = answer.headers();
    expect(refresh).toContain(`0; url=https://${system.loginHost}/`);
    await route.fulfill({ response: answer, headers });
  });
  await startLogin(page);
  const link = page.getByRole("link", { name: "Go on to the login service" });
  await expect(link).toBeVisible();
  await check(page, "page that goes on to the provider");
  await link.click();
  await expect(page.getByLabel("Password", { exact: true })).toBeVisible();
});

test("page for an account without the role (FR-015, FR-016, Q-16)", async ({ page }) => {
  const account = await createAccount({ administrator: false });
  await startLogin(page);
  await fillPassword(page, account);
  await fillCode(page, account);
  await expect(page.getByText(/role (?:is )?missing/iu).first()).toBeVisible();
  await check(page, "Role missing");
});

test("list and forms (FR-015, FR-016, Q-16)", async ({ page }) => {
  // The local system keeps the domains of each earlier run. With 1330 of them, the scans of the list take 90 seconds.
  test.setTimeout(300_000);
  const { domain } = await withDomain();
  void await logInNewAdministrator(page);
  await expect(page.getByRole("row").filter({ hasText: domain })).toBeVisible();
  await check(page, "list of domains");
  await openPage(page, `${adminUi}/domains/new`);
  await expect(field(page, "Domain")).toBeVisible();
  await check(page, "new domain");
  await openDomain(page, domain);
  await expect(field(page, "Next hop")).toHaveValue(valid.nextHop);
  await check(page, "existing domain");
});

test("forms with an error (FR-015, FR-016, Q-16)", async ({ page }) => {
  const { api, domain } = await withDomain();
  void await logInNewAdministrator(page);
  await openNewDomain(page, "a..example", "http://mx.example");
  await save(page);
  await expect(field(page, "Domain")).toHaveAttribute("aria-invalid", "true");
  await check(page, "wrong values");

  await openNewDomain(page, domain, valid.nextHop);
  await save(page);
  await expect(field(page, "Domain")).toHaveAttribute("aria-invalid", "true");
  await check(page, "domain that exists");

  await openDomain(page, domain);
  void await api.apply(domain, { ...valid, nextHop: "next-hop-2.f2.test:1025" });
  await save(page);
  // Contract of the admin UI, table of the answers.
  await expect(page.getByText("Another person changed this domain.").first()).toBeVisible();
  await check(page, "domain that another person changed");
});

test("waiting and applied change (FR-014, FR-015, FR-016, Q-16)", async ({ page }) => {
  const domain = newDomain();
  void await logInNewAdministrator(page);
  // The script of the page asks here for the result. Without an answer, the page stays as it is for the scan.
  const result = `${adminUi}/domains/${domain}/changes/*/result`;
  const held: Route[] = [];
  void await page.route(result, (route) => {
    void held.push(route);
  });
  await openNewDomain(page, domain, valid.nextHop);
  await save(page);
  await expectChangePage(page, domain);
  await check(page, "waiting");
  await page.unroute(result);
  await reloadPage(page);
  await expectWord(resultOf(page), "applied");
  await check(page, "applied");
});

test("a screen reader announces the new result (FR-014)", async ({ page }) => {
  const domain = newDomain();
  void await logInNewAdministrator(page);
  await openNewDomain(page, domain, valid.nextHop);
  const saved = Date.now();
  await save(page);
  await expectChangePage(page, domain);
  // The word changes inside the same element with the role "status" (WCAG 4.1.3). A new page announces nothing.
  await resultOf(page).evaluate((element) => {
    element.dataset["test"] = "same";
  });
  await expectResult(page, "applied", saved);
  await expect(resultOf(page)).toHaveAttribute("data-test", "same");
});

/** A session has one hour without activity. So the test gives the script a shorter time in the real answer. */
async function setTimeLeft(page: Page, time: { secondsLeft: number; canExtend: boolean }): Promise<void> {
  void await page.route(`${adminUi}/session`, async (route) => {
    if (route.request().method() !== "GET") {
      await route.continue();
      return;
    }
    const answer = await route.fetch();
    const real: unknown = await answer.json();
    expect(real).toEqual({ secondsLeft: expect.any(Number), canExtend: true });
    await route.fulfill({ response: answer, json: time });
  });
}

function sessionWarning(page: Page) {
  return page.getByRole("alertdialog", { name: "Your session ends soon" });
}

/** WCAG 2.2.1: a warning at least 20 seconds before the end, one simple action, at least ten times. */
test("a warning comes before the session ends, and one key extends it (FR-016, SC-009)", async ({ page }) => {
  const { domain } = await withDomain();
  void await logInNewAdministrator(page);
  // The warning comes 5 minutes before the end, so here 8 seconds after the start of the page.
  const time = { secondsLeft: 308, canExtend: true };
  await setTimeLeft(page, time);
  await openDomain(page, domain);
  const values = { "Next hop": "next-hop-2.f2.test:1025" } as const;
  await field(page, "Next hop").fill(values["Next hop"]);
  await expect(sessionWarning(page)).toBeHidden();
  time.secondsLeft = 280;
  await expect(sessionWarning(page)).toBeVisible({ timeout: 15_000 });
  // The focus moves into the dialog, so a screen reader reads its title and its text.
  await expect(page.getByRole("button", { name: "Stay logged in" })).toBeFocused();
  await expect(sessionWarning(page)).toHaveAccessibleDescription(/without activity/u);
  await check(page, "warning before the end of the session");

  const extended = page.waitForResponse((answer) => answer.request().method() === "POST" && answer.url() === `${adminUi}/session`);
  await page.keyboard.press("Enter");
  expect(await (await extended).json()).toMatchObject({ canExtend: true });
  await expect(sessionWarning(page)).toBeHidden();
  // The person goes on at the same place, with the same values.
  await expect(field(page, "Next hop")).toBeFocused();
  await expect(field(page, "Next hop")).toHaveValue(values["Next hop"]);
  await saveAndWait(page, domain, "applied");
});

test("each page with a session warns before its end (FR-016, SC-009)", async ({ page }) => {
  const { api, domain } = await withDomain();
  const [change] = await api.changes(domain);
  void await logInNewAdministrator(page);
  await setTimeLeft(page, { secondsLeft: 280, canExtend: true });
  const paths = ["/domains", "/domains/new", `/domains/${domain}`, `/domains/${domain}/changes/${change?.revision ?? 0}`, "/login", "/x"];
  for (const path of paths) {
    // oxlint-disable no-await-in-loop -- one page.
    await openPage(page, `${adminUi}${path}`, path === "/x" ? 404 : 200);
    await expect(sessionWarning(page), path).toBeVisible();
    // Escape is the usual key to close a dialog. It extends the session too.
    await page.keyboard.press("Escape");
    await expect(sessionWarning(page), path).toBeHidden();
    // oxlint-enable no-await-in-loop
  }
});

test("a session that no action can extend also ends with a warning, and the values stay (FR-016, SC-009)", async ({ page }) => {
  void await logInNewAdministrator(page);
  const time = { secondsLeft: 308, canExtend: false };
  await setTimeLeft(page, time);
  const domain = newDomain();
  await openNewDomain(page, domain, valid.nextHop);
  time.secondsLeft = 280;
  const last = page.getByRole("alertdialog", { name: "You must log in again soon" });
  await expect(last).toBeVisible({ timeout: 15_000 });
  await check(page, "warning before the limit of 24 hours");
  await page.keyboard.press("Enter");
  await expect(last).toBeHidden();
  await expect(field(page, "Next hop")).toHaveValue(valid.nextHop);

  time.secondsLeft = 0;
  const ended = page.getByRole("alertdialog", { name: "Your session has ended" });
  await expect(ended).toBeVisible({ timeout: 30_000 });
  await expect(ended.getByRole("link", { name: "Log in" })).toBeVisible();
  await check(page, "end of the session");
  // The person can still copy the values.
  await expect(page.locator("#domain")).toHaveValue(domain);
});

const typed = "typed.example:2525";

/**
 * Opens the page of a change that waits, and types other values into its form. The result comes only after the call of the
 * function that this one gives. Until then, the questions of the script get no answer.
 */
async function typeWhileAChangeWaits(page: Page): Promise<() => Promise<void>> {
  const domain = newDomain();
  const result = `${adminUi}/domains/${domain}/changes/*/result`;
  void await page.route(result, async () => {
    await Promise.resolve();
  });
  await openNewDomain(page, domain, valid.nextHop);
  await save(page);
  await expectChangePage(page, domain);
  await field(page, "Next hop").fill(typed);
  await spamLevel(page, 10).check();
  return async () => {
    await page.unroute(result);
  };
}

/** The script gives up a question after 10 seconds, and asks again after a random wait of at most 2 seconds. */
const nextQuestion = { timeout: 20_000 };

test("the page of a waiting change keeps the typed values after the end of the session (FR-016, SC-009)", async ({ page }) => {
  void await logInNewAdministrator(page);
  const answer = await typeWhileAChangeWaits(page);
  const address = page.url();
  const other = await page.context().newPage();
  await openPage(other, `${adminUi}/domains`);
  await logOutButton(other).click();
  await expect(logOutButton(other)).toBeHidden();
  await answer();

  const ended = page.getByRole("alertdialog", { name: "Your session has ended" });
  await expect(ended).toBeVisible(nextQuestion);
  // No other question comes: the next one would be at most two seconds later.
  const more = page.waitForRequest(/\/result$/u, { timeout: 3000 });
  await expect(more).rejects.toThrow(/timeout/iu);
  await page.keyboard.press("Enter");
  await expect(ended).toBeHidden();
  expect(page.url()).toBe(address);
  await expect(field(page, "Next hop")).toHaveValue(typed);
  await expect(spamLevel(page, 10)).toBeChecked();
});

test("the page of a waiting change says that the role is missing (FR-005)", async ({ page, browser }) => {
  void await logInNewAdministrator(page);
  const answer = await typeWhileAChangeWaits(page);
  // The session of a person without the role takes the place of the first one.
  const without = await browser.newContext();
  const other = await without.newPage();
  const account = await createAccount({ administrator: false });
  await startLogin(other);
  await fillLogin(other, account);
  await expect(other.getByRole("heading", { name: "Role missing" })).toBeVisible();
  await page.context().addCookies((await without.cookies(adminUi)).filter(({ name }) => name === "__Host-session"));
  await without.close();
  await answer();
  await expect(page.getByRole("heading", { name: "Role missing" })).toBeVisible(nextQuestion);
});

/** WCAG 2.2.1 has an exception for a limit of more than 20 hours. */
test("the login pages of the provider have no limit below 20 hours (FR-016, SC-009)", async () => {
  // The first administrator logs in at the realm "master".
  for (const name of ["f2", "master"] as const) {
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion, no-await-in-loop -- format of the administration API. Only two realms.
    const realm = (await (await provider("", "GET", undefined, { realm: name })).json()) as Record<string, number>;
    for (const limit of ["accessCodeLifespanLogin", "accessCodeLifespanUserAction"]) {
      expect.soft(realm[limit], `${limit} of ${name}`).toBeGreaterThan(20 * 60 * 60);
    }
  }
});

const callback = "http://127.0.0.1:1/callback";

test("login pages of the provider: password, set-up of the code, consent (FR-016, Q-16)", async ({ page }) => {
  const account = await createAccount({ administrator: true });
  await openPage(page, authorizationUrl(callback));
  await expect(page.getByLabel("Password", { exact: true })).toBeVisible();
  await check(page, "password");

  const answer = page.waitForResponse((response) => response.request().method() === "POST");
  await fillPassword(page, account, randomUUID());
  await answer;
  await expect(page.getByLabel("Password", { exact: true })).toHaveValue("");
  await check(page, "wrong password");

  await fillPassword(page, account);
  await expect(page.locator("#totpSecret")).toBeAttached();
  await check(page, "set up the one-time code");

  await fillCode(page, account);
  await expect(page.getByRole("button", { name: "Yes" })).toBeVisible();
  await check(page, "consent");
});

test("login page of the provider: one-time code (FR-016, Q-16)", async ({ page, browser }) => {
  const account = await createAccount({ administrator: true });
  const first = await browser.newContext();
  void await apiToken(await first.newPage(), account);
  await first.close();
  await openPage(page, authorizationUrl(callback));
  await fillPassword(page, account);
  await expect(page.getByLabel("One-time code")).toBeVisible();
  await check(page, "one-time code");
});

test("report only: console pages of the provider for the first administrator (1.9)", async ({ page }, testInfo) => {
  const account = await createSecondTemporaryAccount();
  try {
    const console = `https://${system.loginHost}/admin/master/console/#`;
    // The steps of scenario 1.9: the users of the realm f2, a new user, and the users of the realm master.
    const steps = [
      { path: "/f2/users", sign: page.getByRole("heading", { name: "Users" }) },
      { path: "/f2/users/add-user", sign: page.getByRole("heading", { name: "Create user" }) },
      { path: "/master/users", sign: page.getByRole("heading", { name: "Users" }) },
    ];
    await openPage(page, `${console}/f2/users`);
    await fillPassword(page, account);
    for (const { path, sign } of steps) {
      // oxlint-disable no-await-in-loop -- one page.
      // Only the part after "#" can change. Then the browser asks for no page, and there is no answer.
      void await page.goto(`${console}${path}`);
      await expect(sign.first()).toBeVisible({ timeout: 20_000 });
      // An accepted deviation: the faults go into the report, and the test passes.
      const faults = await faultsOf(page);
      void testInfo.annotations.push({ type: `faults of ${path}`, description: faults.join("\n") || "none" });
      // oxlint-enable no-await-in-loop
    }
    await testInfo.attach("console-faults.json", { body: JSON.stringify(testInfo.annotations, null, 2) });
  } finally {
    await removeAccount(account, { realm: "master" });
  }
});
