// oxlint-disable max-lines -- one part of the acceptance tests is one file.
// oxlint-disable import/max-dependencies -- a story test uses most of the test library.
import { randomUUID } from "node:crypto";
import { setTimeout as sleep } from "node:timers/promises";
import { expect, test } from "@playwright/test";
import { faultsOf } from "./lib/accessibility.ts";
import {
  adminUi,
  expectChangePage,
  expectWord,
  field,
  logInNewAdministrator,
  openDomain,
  openEntry,
  resultOf,
  save,
} from "./lib/admin-ui.ts";
import { expectDelivery } from "./lib/clean-mail.ts";
import { damageSettingsCopy } from "./lib/fault.ts";
import { isEvent, logLines } from "./lib/logs.ts";
import { openPage, reloadPage } from "./lib/pages.ts";
import { errorsDuring, expectEarlyProblem, expectProxyLog, expectProxyPage, headersOf } from "./lib/proxy-errors.ts";
import { sendRaw } from "./lib/raw-http.ts";
import { receivedMails, sendMail } from "./lib/mail.ts";
import { testMessage, type MessageName } from "./lib/messages.ts";
import { accepted, gtube, refusalOf, relayDenied, tryAgain } from "./lib/replies.ts";
import { retryWaits } from "./lib/retry-waits.ts";
import { administratorApi, expectProblem, type SettingsApi } from "./lib/settings-api.ts";
import {
  crashPart,
  restartPart,
  startControlPlane,
  startPart,
  stopControlPlane,
  stopPart,
  system,
  type Part,
} from "./lib/system.ts";

const before = { nextHop: "next-hop-1.f2.test:1025", spamLevel: 5 } as const;
const after = { nextHop: "next-hop-2.f2.test:1025", spamLevel: 5 } as const;

function newDomain(): string {
  return `c-${randomUUID().slice(0, 13)}.example`;
}

let api: SettingsApi;
let domain = "";

test.beforeEach(async () => {
  test.setTimeout(300_000);
  // After a crash of the database, Keycloak needs a moment for new connections.
  await expect(async () => {
    api = await administratorApi();
  }).toPass({ timeout: 60_000 });
  domain = newDomain();
  void await api.apply(domain, before);
});

test.afterEach(async () => {
  test.setTimeout(480_000);
  await startControlPlane();
  await startPart("smtp-access");
});

async function send(recipient: string, name: MessageName = "clean"): Promise<{ id: string; reply: string }> {
  const { id, text } = await testMessage(name, recipient);
  const result = await sendMail({ from: "sender@outside.example", recipients: [recipient], message: text });
  return { id, reply: accepted.test(result.data ?? "") ? (result.data ?? "") : refusalOf(result) };
}

/** The test messages of scenario 3.1. */
async function expectNormalMail(): Promise<void> {
  await expectDelivery(domain, "next-hop-1");
  const spam = await send(`user@${domain}`, "gtube");
  expect(spam.reply).toBe(gtube);
  expect(await receivedMails("next-hop-1", spam.id)).toHaveLength(0);
  expect((await send("user@other.example")).reply).toMatch(relayDenied);
}

/** Saves the new next hop, and does not wait for the result. */
async function store(): Promise<void> {
  const etag = (await api.call("GET", `/domains/${domain}`)).headers.get("etag") ?? "";
  const stored = await api.call("PUT", `/domains/${domain}`, { headers: { "if-match": etag }, body: after });
  expect(stored.status).toBe(202);
}

/** Waits for the result of the last change. An API that starts again can refuse a question. */
async function expectApplied(): Promise<void> {
  await expect(async () => {
    expect((await api.changes(domain))[0]).toMatchObject({ newValues: after, result: "applied" });
  }).toPass({ timeout: 60_000 });
}

test("mail flows without the control plane, also after a restart of the mail path (3.1, 3.8, FR-044, FR-052, SC-007, Q-33, Q-47)", async () => {
  const mailPath = ["smtp-access", "content-filter", "mta-in"] as const;
  await expectNormalMail();
  await stopControlPlane();
  await expectNormalMail();
  void await Promise.all(mailPath.map(async (part) => {
    await restartPart(part);
  }));
  // A new pod is ready up to about 1 second before the node sends connections to it. A sender tries again too.
  await expect(async () => {
    await expectDelivery(domain, "next-hop-1");
  }).toPass({ timeout: 30_000 });
  await expectNormalMail();
});

test("a waiting change is applied after a stop of the control plane (3.7, FR-030, FR-031, Q-39)", async ({ page }) => {
  void await logInNewAdministrator(page);
  // Without its answer, the change stays "waiting".
  await stopPart("smtp-access");
  await store();
  await stopControlPlane();
  await startControlPlane();
  expect((await api.changes(domain))[0]?.result).toBe("waiting");
  await startPart("smtp-access");
  await expectApplied();
  const entry = await openEntry(page, domain);
  await expectWord(entry, "applied");
  await expect(entry).toContainText(after.nextHop);
  await expectDelivery(domain, "next-hop-2");
});

async function expectApplyAfterCrash(moment: number): Promise<void> {
  const parts: readonly Part[] = ["config-worker", "config-read", "config-write", "postgresql"];
  // Kubernetes waits longer after each crash of the same pod. A new pod starts again at once.
  await restartPart("postgresql");
  void await Promise.all(parts.slice(0, -1).map(async (part) => {
    await restartPart(part);
  }));
  await store();
  await sleep(moment);
  void await Promise.all(parts.map(async (part) => {
    await crashPart(part);
  }));
  await expectApplied();
  await expectDelivery(domain, "next-hop-2");
}

/** An apply takes about one second. */
for (const moment of [0, 300, 700]) {
  test(`the apply continues after a crash ${moment} ms after the save (3.7, FR-031, Q-39)`, async () => {
    await expectApplyAfterCrash(moment);
  });
}

test("after 60 seconds without an answer of the gateway, the page says so (FR-030)", async ({ page }) => {
  const notConfirmed = "The gateway has not confirmed this change yet. The previous settings can still be in use.";
  void await logInNewAdministrator(page);
  await openDomain(page, domain);
  await field(page, "Next hop").fill(after.nextHop);
  await stopPart("smtp-access");
  const saved = Date.now();
  await save(page);
  await expectChangePage(page, domain);
  const note = resultOf(page).getByText(notConfirmed);
  await expect(note).toBeHidden();
  // The script brings the note, without a reload.
  await expect(note).toBeVisible({ timeout: 80_000 });
  expect(Date.now() - saved).toBeGreaterThanOrEqual(60_000);
  await expect(resultOf(page)).toContainText("waiting");
  expect(await faultsOf(page)).toEqual([]);
  await reloadPage(page);
  await expect(note).toBeVisible();

  await startPart("smtp-access");
  await expectWord(resultOf(page), "applied", { timeout: 30_000 });
  await expect(note).toBeHidden();
  await expectDelivery(domain, "next-hop-2");
});

/** The admin proxy answers itself while a part is away. Its log has the ID of the answer. */
async function expectProxyProblem(part: Part, method: "GET" | "PUT"): Promise<void> {
  const headers = { "x-request-id": 'x","detail":"forged', "if-none-match": "*" };
  const options = { headers, ...(method === "PUT" ? { body: after } : {}) };
  await stopPart(part);
  const answer = await api.call(method, `/domains/${domain}`, options);
  expect(answer.headers.get("strict-transport-security")).toContain("max-age=31536000");
  expect(answer.headers.get("cache-control")).toBe("no-store");
  const problem = await expectProblem(answer, 503, "unavailable");
  expect(Object.keys(problem).toSorted()).toEqual(["instance", "status", "title", "type"]);
  await expectProxyLog(problem, { method, status: 503 });
  await startPart(part);
  // The errors of the API itself stay as they are.
  const own = await api.call(method, "/domains/not-a-name", options);
  expect(await own.json()).toMatchObject({ instance: expect.stringMatching(/^urn:trace:/u) });
}

for (const [part, method] of [["config-read", "GET"], ["config-write", "PUT"]] as const) {
  test(`while ${part} is away, the settings API answers in its error format (FR-025)`, async () => {
    await expectProxyProblem(part, method);
  });
}

test("a request for another protocol gets the error format of the settings API (FR-025)", async () => {
  const lines = ["GET /domains HTTP/1.1", `Host: ${system.apiHost}`, "Connection: Upgrade, close", "Upgrade: other"];
  const answer = await sendRaw(system.apiHost, `${lines.join("\r\n")}\r\n\r\n`);
  void await expectProblem(answer, 400, "malformed");
  expect(answer.headers.get("strict-transport-security")).toContain("max-age=31536000");
});

test("a request that is no correct HTTP gets the error format of the settings API (FR-025)", async () => {
  await expectEarlyProblem(await sendRaw(system.apiHost, "GARBAGE\r\n\r\n"), 400, "malformed");
  // HTTP/1.1 needs the header Host. The client cannot choose the ID.
  await expectEarlyProblem(await sendRaw(system.apiHost, "GET /domains HTTP/1.1\r\nX-Request-Id: 1\r\n\r\n"), 400, "malformed");
  // RFC 9112, section 6.1: a server that does not know a transfer coding answers with 501.
  for (const coding of ["gzip", "other"]) {
    const lines = ["PUT /domains/a.example HTTP/1.1", `Host: ${system.apiHost}`, `Transfer-Encoding: ${coding}`];
    // oxlint-disable-next-line no-await-in-loop -- one check after the other gives one clear message.
    await expectEarlyProblem(await sendRaw(system.apiHost, `${lines.join("\r\n")}\r\n\r\n`), 501, "malformed");
  }
});

/** Sends a path as it is. `fetch` would correct it. */
async function askFor(method: string, path: string, host: string = system.apiHost): Promise<Response> {
  const lines = [`${method} ${path} HTTP/1.1`, `Host: ${host}`, "Connection: close"];
  return await sendRaw(host, `${lines.join("\r\n")}\r\n\r\n`);
}

test("a path with a wrong percent sign gets the error format of the settings API (FR-025)", async () => {
  const wrong = [
    ["GET", "/domains/%zz"],
    ["GET", "/domains/a%"],
    ["GET", "/domains/a%2"],
    ["GET", "/domains/a%?x=1"],
    ["PUT", "/domains/50%off.example"],
  ] as const;
  void await Promise.all(wrong.map(async ([method, path]) => {
    await expectEarlyProblem(await askFor(method, path), 400, "malformed");
  }));
  // These paths are correct. The request has no token, and the settings API itself says so.
  void await Promise.all(["/domains/a%2Fb", "/domains/a.example?x=%zz"].map(async (path) => {
    const problem = await expectProblem(await askFor("GET", path), 401, "unauthenticated");
    expect(problem["instance"], path).toMatch(/^urn:trace:/u);
  }));
});

test("a path with a wrong percent sign gets a page of the admin UI (FR-016)", async () => {
  void await Promise.all(["/domains/%zz", "/domains/a%", "/domains/a%2", "/domains/50%off.example"].map(async (path) => {
    await expectProxyPage(await askFor("GET", path, system.adminHost), 400, "The request is not correct");
  }));
  // These paths are correct. The admin UI itself sends the browser to the login.
  void await Promise.all(["/domains/a%2Fb", "/domains/a.example?x=%zz"].map(async (path) => {
    const answer = await askFor("GET", path, system.adminHost);
    expect(answer.status, path).toBe(303);
    expect(answer.headers.get("location"), path).toMatch(/^\/login/u);
  }));
});

async function expectHeaderLimit(size: number): Promise<void> {
  const host = system.apiHost;
  const lines = Object.entries(headersOf(size)).map(([name, value]) => `${name}: ${value}\r\n`).join("");
  const request = `GET /domains HTTP/1.1\r\nHost: ${host}\r\nConnection: close\r\n${lines}\r\n`;
  await expectEarlyProblem(await sendRaw(host, request), 431, "too-large");
  // `fetch` uses HTTP/2. There, the proxy resets the stream, so there is no answer at all, also with a valid token.
  await expect(api.call("GET", "/domains", { headers: headersOf(size) })).rejects.toThrow("fetch failed");
}

// Each program behind the proxy has a higher limit. So its own error never comes, which is no `Problem`.
for (const size of [17, 30, 90]) {
  test(`headers of ${size} KB get the error format of the settings API (FR-025)`, async () => {
    await expectHeaderLimit(size);
  });
}

test("usual headers reach the settings API, also with an expectation (FR-025)", async () => {
  expect((await api.call("GET", "/domains", { headers: headersOf(12) })).status).toBe(200);
  // RFC 9110, section 10.1.1: a server does not have to know another expectation than "100-continue".
  for (const value of ["other", "100-continue"]) {
    const lines = ["GET /domains HTTP/1.1", `Host: ${system.apiHost}`, `Expect: ${value}`, "Connection: close"];
    // oxlint-disable-next-line no-await-in-loop -- one check after the other gives one clear message.
    const answer = await sendRaw(system.apiHost, `${lines.join("\r\n")}\r\n\r\n`);
    // The request has no token, and the settings API itself says so.
    // oxlint-disable-next-line no-await-in-loop -- as above.
    const problem = await expectProblem(answer, 401, "unauthenticated");
    expect(problem["instance"]).toMatch(/^urn:trace:/u);
  }
});

for (const { part, host, path, ownError } of [
  { part: "admin-ui", host: system.adminHost, path: "/login", ownError: "Page not found" },
  { part: "keycloak", host: system.loginHost, path: "/realms/f2/account", ownError: "Page not found" },
] as const) {
  test(`while ${part} is away, the admin proxy shows a page without details of the connection (FR-016)`, async ({ page }) => {
    const address = `https://${host}${path}`;
    // The pod is still known for a moment after a crash. The error of the proxy is then another one than without a pod.
    const errors = await errorsDuring(address, crashPart(part));
    expect(errors.length, "errors during the crash").toBeGreaterThan(0);
    for (const answer of errors) {
      // oxlint-disable-next-line no-await-in-loop -- one check after the other gives one clear message.
      await expectProxyPage(answer);
    }
    await stopPart(part);
    await expectProxyPage(await fetch(address));
    await openPage(page, address, 503);
    await expect(page.getByRole("heading", { level: 1 })).toContainText("not available");
    expect(await faultsOf(page)).toEqual([]);
    await startPart(part);
    // The errors of the part itself stay as they are.
    const own = await fetch(`https://${host}/x`, { headers: { accept: "text/html" } });
    expect(own.status).toBe(404);
    expect(await own.text()).toContain(ownError);
  });
}

test("a damaged copy counts as absent until the control plane supplies the settings again (FR-039, FR-052)", async () => {
  await stopControlPlane();
  await stopPart("smtp-access");
  await damageSettingsCopy();
  await startPart("smtp-access");
  expect((await send(`user@${domain}`)).reply).toMatch(tryAgain);
  expect((await send("user@other.example")).reply).toMatch(tryAgain);
  const lines = await logLines("smtp-access");
  expect(lines.some((line) => isEvent(line, "a revision on the disk counts as absent"))).toBe(true);
  await startControlPlane();
  await expect.poll(async () => (await send(`user@${domain}`)).reply, { intervals: retryWaits(), timeout: 30_000 }).toMatch(accepted);
  await expectNormalMail();
});

test("while the identity provider is down, an open session works until its token ends (edge case, FR-006)", async ({ page }) => {
  // The token is valid for 5 minutes.
  test.setTimeout(480_000);
  void await logInNewAdministrator(page);
  await openDomain(page, domain);
  await stopPart("keycloak");
  await reloadPage(page);
  await expect(field(page, "Next hop")).toHaveValue(before.nextHop);
  await sleep(300_000);

  await field(page, "Next hop").fill(after.nextHop);
  await save(page);
  await expect(page.getByText("The login service does not answer. Try again later.")).toBeVisible();
  await expect(page.getByRole("textbox")).toHaveCount(0);
  expect(await faultsOf(page)).toEqual([]);
  await expectDelivery(domain, "next-hop-1");

  await startPart("keycloak");
  // The session stays, and nothing was stored.
  await openDomain(page, domain);
  await expect(page).toHaveURL(`${adminUi}/domains/${domain}`);
  await expect(field(page, "Next hop")).toHaveValue(before.nextHop);
  const entry = await openEntry(page, domain);
  await expectWord(entry, "applied");
});
