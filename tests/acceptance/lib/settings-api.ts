import { createAccount } from "./accounts.ts";
import { apiToken } from "./login.ts";
import { chromium, expect } from "@playwright/test";
import { setTimeout as sleep } from "node:timers/promises";
import { system } from "./system.ts";

export interface DomainSettings {
  readonly nextHop: string;
  readonly spamLevel: 1 | 5 | 10;
}

/** The record of a change: who, what and when. Format: settings-api.openapi.yaml. */
export interface Change {
  readonly revision: number;
  readonly changedAt: string;
  readonly actor: { readonly issuer: string; readonly subject: string; readonly name: string };
  readonly domain: string;
  readonly action: "add" | "change";
  readonly oldValues?: DomainSettings;
  readonly newValues: DomainSettings;
  readonly result: "waiting" | "appliedInPart" | "applied" | "failed";
  readonly reason?: string;
  /** Only with the result `failed`: the servers that refused the change. */
  readonly refusedBy?: readonly string[];
  /** The servers that did not confirm the change and did not refuse it. Always with `appliedInPart`, later also with `waiting`. */
  readonly missingServers?: readonly string[];
  readonly finishedAt?: string;
}

/** FR-051, SC-011: while all parts run, each saved change is "applied" or "failed" after this number of milliseconds. */
export const applyLimit = 5000;

interface CallOptions {
  readonly headers?: Record<string, string>;
  readonly body?: unknown;
  /** Sent as it is, also if it is not JSON. */
  readonly rawBody?: string;
}

/** Calls the settings API as a script of an administrator does. */
export class SettingsApi {
  readonly #token: string;

  constructor(token: string) {
    this.#token = token;
  }

  async call(method: string, path: string, options: CallOptions = {}): Promise<Response> {
    const body = options.rawBody ?? (options.body === undefined ? undefined : JSON.stringify(options.body));
    return await fetch(`https://${system.apiHost}${path}`, {
      method,
      headers: { authorization: `Bearer ${this.#token}`, "content-type": "application/json", ...options.headers },
      ...(body === undefined ? {} : { body }),
    });
  }

  /** Adds or changes a domain, and waits until each mail server uses the change. */
  async apply(domain: string, settings: DomainSettings): Promise<Change> {
    const found = await this.call("GET", `/domains/${domain}`);
    const headers: Record<string, string> =
      found.status === 404 ? { "if-none-match": "*" } : { "if-match": found.headers.get("etag") ?? "" };
    const saved = Date.now();
    const stored = await this.call("PUT", `/domains/${domain}`, { headers, body: settings });
    if (stored.status !== 202) {
      throw new Error(`PUT ${domain}: ${stored.status} ${await stored.text()}`);
    }
    const change = await this.result(stored.headers.get("location") ?? "", saved);
    if (change.result !== "applied") {
      throw new Error(`${domain}: ${change.result} ${change.reason ?? ""}`);
    }
    return change;
  }

  /** The records of all changes to a domain, newest first. */
  async changes(domain: string): Promise<Change[]> {
    const answer = await this.call("GET", `/changes?domain=${encodeURIComponent(domain)}`);
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- settings-api.openapi.yaml.
    return ((await answer.json()) as { changes: Change[] }).changes;
  }

  /** Waits for the final result of a change. "Applied in part" is not final. It throws if the result comes later than `applyLimit` after the save. */
  async result(location: string, saved: number): Promise<Change> {
    for (;;) {
      // oxlint-disable-next-line no-await-in-loop -- each question comes after the answer before it.
      const answer = await this.call("GET", location);
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion, no-await-in-loop -- settings-api.openapi.yaml.
      const change = (await answer.json()) as Change;
      const time = Date.now() - saved;
      if (time > applyLimit) {
        throw new Error(`${location}: "${change.result}" ${time} ms after the save, the limit is ${applyLimit} ms (FR-051, SC-011)`);
      }
      if (change.result === "applied" || change.result === "failed") {
        return change;
      }
      // oxlint-disable-next-line no-await-in-loop -- as above.
      await sleep(100);
    }
  }
}

/** Logs a new administrator in through the browser. */
export async function administratorApi(): Promise<SettingsApi> {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    return new SettingsApi(await apiToken(page, await createAccount({ administrator: true })));
  } finally {
    await browser.close();
  }
}

/** settings-api.openapi.yaml: each error has the format of RFC 9457. */
export async function expectProblem(answer: Response, status: number, type: string): Promise<Record<string, unknown>> {
  expect(answer.status).toBe(status);
  expect(answer.headers.get("content-type")).toMatch(/^application\/problem\+json\b/u);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the checks below read it.
  const problem = (await answer.json()) as Record<string, unknown>;
  expect(problem).toMatchObject({ type: `https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#${type}`, status });
  expect(problem["title"]).toEqual(expect.stringMatching(/\S/u));
  return problem;
}
