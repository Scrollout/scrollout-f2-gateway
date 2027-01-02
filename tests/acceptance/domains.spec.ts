// oxlint-disable max-lines -- one part of the acceptance tests is one file.
import { randomUUID } from "node:crypto";
import { expect, test, type Page } from "@playwright/test";
import { accountId, createAccount } from "./lib/accounts.ts";
import {
  adminUi,
  expectChangePage,
  expectResult,
  expectSummary,
  expectWord,
  expectWrong,
  field,
  helpOf,
  logInNewAdministrator,
  openDomain,
  openEntry,
  openNewDomain,
  resultOf,
  save,
  saveAndWait,
} from "./lib/admin-ui.ts";
import { apiToken } from "./lib/login.ts";
import { logLines, newTrace } from "./lib/logs.ts";
import { openPage } from "./lib/pages.ts";
import { administratorApi, expectProblem, SettingsApi } from "./lib/settings-api.ts";
import { system } from "./lib/system.ts";

const nextHop1 = "next-hop-1.f2.test:1025";
const nextHop2 = "next-hop-2.f2.test:1025";
const valid = { nextHop: nextHop1, spamLevel: 5 } as const;

/** Each test has its own domain, so the tests can run at the same time. */
function newDomain(): string {
  return `d-${randomUUID().slice(0, 13)}.example`;
}

let api: SettingsApi;

test.beforeAll(async () => {
  api = await administratorApi();
});

/** Nothing is stored: the domain is not there, and it has no change record. */
async function expectNotStored(domain: string): Promise<void> {
  const found = await api.call("GET", `/domains/${domain}`);
  expect(found.status, `${domain} is not stored`).toBe(404);
  expect(await api.changes(domain)).toEqual([]);
}

test("a new domain is waiting, then applied, and the list shows it (1.1, FR-010, FR-020, FR-051)", async ({ page }) => {
  const domain = newDomain();
  void await logInNewAdministrator(page);
  // Contract of the admin UI: the list has the button "Add domain".
  const add = { name: "Add domain" };
  await page.getByRole("button", add).or(page.getByRole("link", add)).click();
  await expect(page).toHaveURL(`${adminUi}/domains/new`);
  await field(page, "Domain").fill(domain);
  await field(page, "Next hop").fill(nextHop1);
  await saveAndWait(page, domain, "applied");

  const entry = await openEntry(page, domain);
  await expect(entry).toContainText(nextHop1);
  // A new form has the level 5 ("Valid values"). A cell can also hold its label.
  await expect(entry.getByRole("cell", { name: /(?:^|\s)5$/u })).toBeVisible();
  await expectWord(entry, "applied");
  const changes = await api.changes(domain);
  expect(changes).toHaveLength(1);
  expect(changes[0]).toMatchObject({ action: "add", newValues: valid, result: "applied" });
});

test("the same form changes the next hop, and the domain name is fixed (FR-011, FR-051)", async ({ page }) => {
  const domain = newDomain();
  void await api.apply(domain, valid);
  void await logInNewAdministrator(page);
  await openDomain(page, domain);
  await expect(field(page, "Domain")).toHaveValue(domain);
  // Contract of the admin UI: read-only for an existing domain.
  await expect(field(page, "Domain")).not.toBeEditable();
  await expect(field(page, "Next hop")).toHaveValue(nextHop1);
  await field(page, "Next hop").fill(nextHop2);
  await saveAndWait(page, domain, "applied");
  await expect(await openEntry(page, domain)).toContainText(nextHop2);
});

test("each field has a label and a help text in plain words (FR-012, Q-126)", async ({ page }) => {
  void await logInNewAdministrator(page);
  await openPage(page, `${adminUi}/domains/new`);
  // Contract of the admin UI, table "Form": an example of a domain, and that its name cannot change later.
  await expect(field(page, "Domain")).toHaveAccessibleDescription(/[a-z0-9-]+\.[a-z]{2,}/iu);
  await expect(field(page, "Domain")).toHaveAccessibleDescription(/change/iu);
  // The same table: the default port, and the encryption that the server must offer.
  await expect(field(page, "Next hop")).toHaveAccessibleDescription(/\b25\b/u);
  await expect(field(page, "Next hop")).toHaveAccessibleDescription(/STARTTLS/u);
});

test("a wrong next hop shows problem and solution next to the field (1.4, FR-013, FR-021, Q-126)", async ({ page }) => {
  const domain = newDomain();
  void await logInNewAdministrator(page);
  const help = await helpOf(page, "Next hop");
  // "Valid values": the examples of rejected next hops.
  for (const wrong of ["", "http://mx.example", "mx.example:70000", system.mailAddress]) {
    // oxlint-disable-next-line no-await-in-loop -- one page, so one value after the other.
    await test.step(`next hop "${wrong}"`, async () => {
      await openNewDomain(page, domain, wrong);
      await save(page);
      await expectWrong(page, "Next hop", help);
      await expect(field(page, "Domain")).not.toHaveAttribute("aria-invalid", "true");
      await expectSummary(page, "Next hop");
      // All entered values stay.
      await expect(field(page, "Domain")).toHaveValue(domain);
      await expect(field(page, "Next hop")).toHaveValue(wrong);
      await expectNotStored(domain);
    });
  }
});

test("two wrong values have a message each (FR-013, FR-021, Q-126)", async ({ page }) => {
  void await logInNewAdministrator(page);
  const helpDomain = await helpOf(page, "Domain");
  const helpNextHop = await helpOf(page, "Next hop");
  // "Valid values": the examples of rejected domains.
  // The settings API gets the domain in the path, so a slash alone is a special case.
  for (const wrong of ["user@a.example", "a..example", "/"]) {
    // oxlint-disable-next-line no-await-in-loop -- one page, so one value after the other.
    await test.step(`domain "${wrong}"`, async () => {
      await openNewDomain(page, wrong, "http://mx.example");
      await save(page);
      await expectWrong(page, "Domain", helpDomain);
      await expectWrong(page, "Next hop", helpNextHop);
      await expectSummary(page, "Domain", "Next hop");
      await expect(field(page, "Domain")).toHaveValue(wrong);
      await expect(field(page, "Next hop")).toHaveValue("http://mx.example");
    });
  }
});

test("a domain that exists in other case is rejected, with a link to it (FR-013, FR-021)", async ({ page }) => {
  const domain = newDomain();
  void await api.apply(domain, valid);
  void await logInNewAdministrator(page);
  const help = await helpOf(page, "Domain");
  await openNewDomain(page, domain.toUpperCase(), nextHop2);
  await save(page);
  await expectWrong(page, "Domain", help);
  // Contract of the admin UI: `412 domain-exists` shows a link to this domain.
  await expect(page.locator(`a[href$="/domains/${domain}" i]`).first()).toBeVisible();
  await expect(field(page, "Domain")).toHaveValue(domain.toUpperCase());
  await expect(field(page, "Next hop")).toHaveValue(nextHop2);
  expect(await api.changes(domain)).toHaveLength(1);
});

/** Sends the open form in the background, as the first click of a double click does. */
async function saveFirst(page: Page): Promise<void> {
  const button = page.getByRole("button", { name: "Save" });
  const status = await button.evaluate(async (element: HTMLButtonElement) => {
    const { form } = element;
    if (form === null) {
      throw new Error("the button has no form");
    }
    const values = [...new FormData(form)].map(([name, value]) => [name, typeof value === "string" ? value : ""]);
    const answer = await fetch(form.action, { method: "POST", body: new URLSearchParams(values) });
    return answer.status;
  });
  expect(status, "the first save").toBe(200);
}

test("two saves of the same form store one change, and the page shows its result (FR-022, FR-027, FR-051, SC-011)", async ({ page }) => {
  const domain = newDomain();
  void await logInNewAdministrator(page);
  await openNewDomain(page, domain, nextHop1);
  let saved = Date.now();
  await saveFirst(page);
  await save(page);
  await expect(page).toHaveURL((url) => url.href.startsWith(`${adminUi}/domains/${domain}/changes/`));
  await expectResult(page, "applied", saved);
  expect(await api.changes(domain)).toHaveLength(1);

  await openDomain(page, domain);
  // The API stores the next hop in lower case.
  await field(page, "Next hop").fill(nextHop2.toUpperCase());
  saved = Date.now();
  await saveFirst(page);
  await save(page);
  await expect(page).toHaveURL((url) => url.href.startsWith(`${adminUi}/domains/${domain}/changes/`));
  await expectResult(page, "applied", saved);
  const changes = await api.changes(domain);
  expect(changes).toHaveLength(2);
  expect(changes[0]).toMatchObject({ action: "change", newValues: { nextHop: nextHop2 } });
});

test("the second of two administrators sees the change of the first (1.5, FR-022, Q-43)", async ({ browser }) => {
  const domain = newDomain();
  void await api.apply(domain, valid);
  const contexts = await Promise.all([browser.newContext(), browser.newContext()]);
  try {
    const [first, second] = await Promise.all(
      contexts.map(async (context) => {
        const page = await context.newPage();
        void await logInNewAdministrator(page);
        await openDomain(page, domain);
        return page;
      }),
    );
    if (first === undefined || second === undefined) {
      throw new Error("no page");
    }
    await field(first, "Next hop").fill(nextHop2);
    await saveAndWait(first, domain, "applied");

    const entered = "next-hop-1.f2.test:2525";
    await field(second, "Next hop").fill(entered);
    await save(second);
    // Contract of the admin UI: the text for `412 domain-changed`, and the current values next to the entered ones.
    await expect(second.getByText("Another person changed this domain.").first()).toBeVisible();
    await expect(second.getByText(nextHop2).first()).toBeVisible();
    await expect(field(second, "Next hop")).toHaveValue(entered);
    const stored = await api.changes(domain);
    expect(stored).toHaveLength(2);
    expect(stored[0]?.newValues.nextHop).toBe(nextHop2);

    // A new save uses the new version.
    await field(second, "Next hop").fill(nextHop1);
    await saveAndWait(second, domain, "applied");
    expect((await api.changes(domain))[0]).toMatchObject({ oldValues: { nextHop: nextHop2 }, newValues: valid });
  } finally {
    void await Promise.all(contexts.map(async (context) => {
      await context.close();
    }));
  }
});

test("a value with script code is only text (FR-024, Q-03)", async ({ page }) => {
  const code = `"><script>window.name="ran"</script><img src=x onerror="window.name='ran'">`;
  void await logInNewAdministrator(page);
  const help = await helpOf(page, "Next hop");
  await openNewDomain(page, code, code);
  await save(page);
  await expectWrong(page, "Next hop", help);
  // The value stays in the field as it is, and the page has no element from it.
  await expect(field(page, "Domain")).toHaveValue(code);
  await expect(field(page, "Next hop")).toHaveValue(code);
  await expect(page.locator('script:not([src]), img[src="x"]')).toHaveCount(0);
  expect(await page.evaluate(() => window.name)).not.toBe("ran");
});

test("the UI and the API give the same check, result and record (1.10, FR-017)", async ({ page }) => {
  const [inUi, inApi] = [newDomain(), newDomain()];
  const wrong = "http://mx.example";
  const account = await logInNewAdministrator(page);
  const help = await helpOf(page, "Next hop");
  await openNewDomain(page, inUi, wrong);
  await save(page);
  await expectWrong(page, "Next hop", help);
  await field(page, "Next hop").fill(nextHop1);
  await saveAndWait(page, inUi, "applied");

  const other = await page.context().browser()?.newContext();
  if (other === undefined) {
    throw new Error("no browser");
  }
  const direct = new SettingsApi(await apiToken(await other.newPage(), account));
  await other.close();
  const rejected = await direct.call("PUT", `/domains/${inApi}`, {
    headers: { "if-none-match": "*" },
    body: { ...valid, nextHop: wrong },
  });
  expect(rejected.status).toBe(422);
  void await direct.apply(inApi, valid);

  const [uiRecord] = await api.changes(inUi);
  const [apiRecord] = await api.changes(inApi);
  expect(uiRecord).toBeDefined();
  const own = { revision: 0, changedAt: "", finishedAt: "", domain: "" };
  expect({ ...uiRecord, ...own }).toEqual({ ...apiRecord, ...own });
});

test("a change of the API appears in the list and in the form (FR-010, FR-017)", async ({ page }) => {
  const domain = newDomain();
  void await api.apply(domain, valid);
  void await logInNewAdministrator(page);
  await expect(await openEntry(page, domain)).toContainText(nextHop1);
  await openDomain(page, domain);
  await field(page, "Next hop").fill(nextHop2);
  const saved = Date.now();
  await save(page);
  await expectChangePage(page, domain);
  // The word and the record have the same result.
  await expectResult(page, "applied", saved);
  await expect(resultOf(page)).not.toContainText("waiting");
  const revision = new URL(page.url()).pathname.split("/").at(-1);
  const record = await api.call("GET", `/changes/${revision ?? ""}`);
  expect(await record.json()).toMatchObject({ domain, result: "applied", newValues: { nextHop: nextHop2 } });
});

test("the record of a change says who, what and when (1.11, FR-020, FR-026, Q-13)", async ({ page }) => {
  const domain = newDomain();
  const account = await createAccount({ administrator: true });
  const own = new SettingsApi(await apiToken(page, account));
  const before = Date.now();
  void await own.apply(domain, valid);
  void await own.apply(domain, { nextHop: nextHop2, spamLevel: 10 });
  const after = Date.now();

  const records = await api.changes(domain);
  const actor = {
    issuer: `https://${system.loginHost}/realms/f2`,
    subject: await accountId(account),
    name: expect.stringMatching(/\S/u),
  };
  // Newest first. RFC 3339 with "Z".
  const time = expect.stringMatching(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z$/u);
  const common = { actor, domain, changedAt: time, finishedAt: time, result: "applied" };
  const revision = expect.any(Number);
  expect(records).toEqual([
    { ...common, revision, action: "change", oldValues: valid, newValues: { nextHop: nextHop2, spamLevel: 10 } },
    { ...common, revision, action: "add", newValues: valid },
  ]);
  for (const record of records) {
    expect(Date.parse(record.changedAt)).toBeGreaterThanOrEqual(before - 1000);
    expect(Date.parse(record.changedAt)).toBeLessThanOrEqual(after + 1000);
    // One change is one revision.
    // oxlint-disable-next-line no-await-in-loop -- only two.
    const single = await api.call("GET", `/changes/${record.revision}`);
    // oxlint-disable-next-line no-await-in-loop -- as above.
    expect(await single.json()).toEqual(record);
  }
});

test("each wrong value is rejected with its field and reason (FR-017, FR-021, FR-024)", async () => {
  // "Valid values" and `ValueFault` in the contract. Without a code: the contract does not say which one fits.
  const cases: { domain?: string; values?: Record<string, unknown>; field: string; code?: string }[] = [
    { domain: "user@a.example", field: "domain", code: "not-a-domain-name" },
    { domain: "a..example", field: "domain", code: "not-a-domain-name" },
    { domain: "/", field: "domain", code: "not-a-domain-name" },
    { values: { nextHop: "" }, field: "nextHop" },
    { values: { nextHop: "http://mx.example" }, field: "nextHop", code: "not-a-next-hop" },
    { values: { nextHop: "<script>alert(1)</script>" }, field: "nextHop", code: "not-a-next-hop" },
    { values: { nextHop: "mx.example:70000" }, field: "nextHop", code: "port-out-of-range" },
    { values: { nextHop: system.mailAddress }, field: "nextHop", code: "is-the-gateway" },
    { values: { spamLevel: 0 }, field: "spamLevel", code: "not-an-offered-level" },
    { values: { spamLevel: 7 }, field: "spamLevel", code: "not-an-offered-level" },
    { values: { spamLevel: "high" }, field: "spamLevel" },
  ];
  void await Promise.all(
    cases.map(async (wrong) => {
      const domain = wrong.domain ?? newDomain();
      const answer = await api.call("PUT", `/domains/${encodeURIComponent(domain)}`, {
        headers: { "if-none-match": "*" },
        body: { ...valid, ...wrong.values },
      });
      const problem = await expectProblem(answer, 422, "invalid-values");
      const fault = {
        field: wrong.field,
        code: wrong.code ?? expect.any(String),
        detail: expect.stringMatching(/\S/u),
      };
      expect(problem["errors"], JSON.stringify(wrong)).toEqual([fault]);
      if (wrong.domain === undefined) {
        await expectNotStored(domain);
      }
    }),
  );
  const list = await (await api.call("GET", "/domains")).text();
  expect(list).not.toContain("user@a.example");
  expect(list).not.toContain("a..example");
});

test("one answer names each wrong field (FR-021)", async () => {
  const answer = await api.call("PUT", "/domains/a..example", {
    headers: { "if-none-match": "*" },
    body: { nextHop: "http://mx.example", spamLevel: 7 },
  });
  // The contract: `errors` names each field.
  const problem = await expectProblem(answer, 422, "invalid-values");
  const errors = ["domain", "nextHop", "spamLevel"].map((name) => expect.objectContaining({ field: name }));
  expect(problem["errors"]).toHaveLength(3);
  expect(problem["errors"]).toEqual(expect.arrayContaining(errors));
});

test("a change needs the version on which it is based (FR-022, FR-023, Q-43)", async () => {
  const domain = newDomain();
  void await api.apply(domain, valid);
  const path = `/domains/${domain}`;
  const old = (await api.call("GET", path)).headers.get("etag") ?? "";
  void await api.apply(domain, { ...valid, nextHop: nextHop2 });
  const body = { ...valid, nextHop: "192.0.2.1" };

  const stale = await api.call("PUT", path, { headers: { "if-match": old }, body });
  void await expectProblem(stale, 412, "domain-changed");
  void await expectProblem(await api.call("PUT", path, { body }), 428, "precondition-required");
  // Upper and lower case are equal.
  const again = await api.call("PUT", `/domains/${domain.toUpperCase()}`, { headers: { "if-none-match": "*" }, body });
  void await expectProblem(again, 412, "domain-exists");

  expect(await api.changes(domain)).toHaveLength(2);
  expect(await (await api.call("GET", path)).json()).toEqual({ domain, nextHop: nextHop2, spamLevel: 5 });
});

test("each error has one format without internal details, and the log has its entry (FR-025, Q-22)", async () => {
  const domain = newDomain();
  const path = `/domains/${domain}`;
  const add = { "if-none-match": "*" };
  const requests = [
    { method: "PUT", path, headers: add, rawBody: "{", status: 400, type: "malformed" },
    { method: "PUT", path, headers: add, body: { ...valid, other: 1 }, status: 400, type: "malformed" },
    { method: "PUT", path, headers: { ...add, "if-match": '"1"' }, body: valid, status: 400, type: "malformed" },
    { method: "GET", path, headers: { authorization: "Bearer wrong" }, status: 401, type: "unauthenticated" },
    { method: "GET", path, status: 404, type: "not-found" },
    { method: "GET", path: "/changes/1", status: 404, type: "not-found" },
    { method: "DELETE", path, status: 405, type: "method-not-allowed" },
    { method: "PUT", path, headers: { ...add, "content-type": "text/plain" }, body: valid, status: 415, type: "unsupported-media-type" },
    { method: "PUT", path, headers: add, body: { ...valid, spamLevel: 7 }, status: 422, type: "invalid-values" },
    { method: "PUT", path, body: valid, status: 428, type: "precondition-required" },
  ];
  // Internal details: names of internal parts, internal addresses, program errors, database queries.
  const internal =
    /config-(?:read|write|worker)|smtp-access|admin-ui|content-filter|mta-in|postgres|keycloak|\b10\.4[23]\.|\.go\b|goroutine|panic|json:|strconv|pgx|SQLSTATE|\bSELECT\b|\bINSERT\b/iu;
  const traces = await Promise.all(
    requests.map(async ({ status, type, ...request }) => {
      const trace = newTrace();
      const headers = { ...request.headers, ...trace.headers };
      const answer = await api.call(request.method, request.path, { ...request, headers });
      const problem = await expectProblem(answer, status, type);
      expect(problem["instance"]).toBe(`urn:trace:${trace.id}`);
      expect(JSON.stringify(problem)).not.toMatch(internal);
      return trace.id;
    }),
  );
  await expectNotStored(domain);
  await expect
    .poll(async () => {
      const lines = [...(await logLines("config-read")), ...(await logLines("config-write"))];
      const logged = new Set(lines.map((line) => line["traceId"]));
      return requests.filter((_, index) => !logged.has(traces[index])).map(({ type }) => type);
    }, { message: "errors without a line in the log" })
    .toEqual([]);
});
