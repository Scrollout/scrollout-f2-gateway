/** The three servers of the filter check next to smtp-access: two play config-read and config-write, and one compares the calls of Rspamd. */
import { readFileSync } from "node:fs";
import { createServer, request as call, type IncomingMessage, type ServerResponse } from "node:http";
import { buffer } from "node:stream/consumers";

export interface PublishedDomain {
  readonly domain: string;
  readonly nextHop: { readonly host: string; readonly port: number };
  readonly spamLevel: number;
}

/** Plays config-read for smtp-access: one published revision. */
export function publishSettings(domains: readonly PublishedDomain[]): void {
  const answers: Readonly<Record<string, unknown>> = {
    "/publishedRevisions": { current: 1, newestApplied: 1, revisions: [1], refused: [] },
    "/publishedRevisions/1": { formatVersion: 1, revision: 1, domains },
  };
  void createServer((request, response) => {
    const answer = answers[request.url ?? ""];
    void response.writeHead(answer === undefined ? 404 : 200, { "Content-Type": "application/json" });
    void response.end(JSON.stringify(answer ?? {}));
  }).listen(8081);
}

type Check = (value: unknown) => boolean;

/** Each field must be in this list and pass its check. A field that is not required can be absent. */
function hasFields(value: unknown, fields: Readonly<Record<string, Check>>, required: readonly string[] = []): boolean {
  return typeof value === "object" && value !== null && required.every((name) => Object.hasOwn(value, name)) &&
    Object.entries(value).every(([name, field]) => fields[name]?.(field) === true);
}

const isText: Check = (value) => typeof value === "string";
const isListOf = (check: Check): Check => (value) => Array.isArray(value) && value.length <= 10_000 && value.every((entry) => check(entry));

/** MessageEnvelope in contracts/message-settings.tsp. */
const isEnvelope = (body: string): boolean => hasFields(JSON.parse(body), { revision: isText, recipients: isListOf(isText) });

const endpointOf = ({ method, url, headers }: Readonly<IncomingMessage>): string => [method, url, headers["content-type"]].join(" ");

function passOn({ method = "", url = "", headers }: Readonly<IncomingMessage>, content: Readonly<Buffer>, response: ServerResponse): void {
  void call({ host: "smtp-access.f2.test", port: 20_080, method, path: url, headers }, (answer) => {
    void response.writeHead(answer.statusCode ?? 502, answer.headers);
    void answer.pipe(response);
  }).on("error", () => {
    void response.destroy();
  }).end(content);
}

/**
 * Stands between Rspamd and smtp-access, and compares each call of the real Rspamd with contracts/message-settings.tsp.
 * The contract test of smtp-access uses the same example, so both sides follow one contract.
 */
export class MessageSettings {
  readonly #example = JSON.stringify(JSON.parse(readFileSync("/contracts/message-settings.example.json", "utf8")));
  readonly #faults = new Set<string>();
  #hasExample = false;
  #isAway = false;

  /** Passes each call on to smtp-access, and the answer back to Rspamd. */
  listen(): void {
    void createServer((request, response) => {
      void this.#answer(request, response);
    }).listen(20_090);
  }

  /** From now on, no message gets its settings. */
  goAway(): void {
    this.#isAway = true;
  }

  async #answer(request: IncomingMessage, response: ServerResponse): Promise<void> {
    const content = await buffer(request);
    const body = content.toString();
    if (endpointOf(request) !== "POST /messageSettings application/json" || !isEnvelope(body)) {
      void this.#faults.add(`${endpointOf(request)} ${body}`);
    }
    this.#hasExample ||= body === this.#example;
    if (this.#isAway) {
      void response.writeHead(503).end();
    } else {
      passOn(request, content, response);
    }
  }

  /** The calls that break the contract. The first message of the check is the one of the example. */
  faults(): readonly string[] {
    return this.#hasExample ? [...this.#faults] : [`No call was like the example: ${this.#example}`, ...this.#faults];
  }
}

/** The part of ServerReport in contracts/server-reports.tsp that decides the answer. */
interface ServerReport {
  readonly registered: boolean;
  readonly current?: number;
  readonly refused: readonly { readonly revision: number }[];
}

interface StoredReport extends ServerReport {
  readonly number: number;
  readonly tag: string;
}

interface Answer {
  readonly status: number;
  readonly body: unknown;
  readonly tag?: string;
}

/** publishSettings publishes only this revision, so a report can name no other one. */
const isRevision: Check = (value) => value === 1;
const refusalReasons: ReadonlySet<unknown> = new Set(["unknownFormat", "invalidContent", "cannotStoreRevision", "baseRefused"]);
const isRefusal: Check = (value) => hasFields(value, { revision: isRevision, reason: (reason) => refusalReasons.has(reason) }, ["revision", "reason"]);

/** ServerReport in contracts/server-reports.tsp. */
const isReport = (value: unknown): value is ServerReport => hasFields(value, {
  registered: (registered) => typeof registered === "boolean", current: isRevision, refused: isListOf(isRefusal), removed: isListOf(isRevision),
}, ["registered", "refused", "removed"]);

const problem = (status: number, kind: string): Answer => ({
  status, body: { type: `https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#${kind}`, title: kind, status, instance: "/serverReports" },
});

/** One precondition is necessary: the tag of the replaced report, or "*" for the first report of a server. */
function checkPrecondition({ "if-match": replaced, "if-none-match": first }: Readonly<IncomingMessage["headers"]>, stored: StoredReport | undefined): Answer | undefined {
  if (replaced === undefined && first === undefined) {
    return problem(428, "precondition-required");
  }
  if (replaced === undefined ? first !== "*" : first !== undefined || !/^"\d+"$/u.test(replaced)) {
    return problem(400, "malformed");
  }
  return replaced === stored?.tag ? undefined : problem(412, "report-outdated");
}

function parse(body: string): unknown {
  try {
    return JSON.parse(body);
  } catch {
    return undefined;
  }
}

/** Stores a report in place of the one that it replaces, or nothing. */
function putReport(reports: Map<string, StoredReport>, server: string, headers: Readonly<IncomingMessage["headers"]>, body: string): Answer {
  const stored = reports.get(server);
  const refusal = checkPrecondition(headers, stored);
  if (refusal !== undefined) {
    return refusal;
  }
  if (headers["content-type"] !== "application/json") {
    return problem(415, "unsupported-media-type");
  }
  const report = parse(body);
  // Each stored server is registered, because nobody removes one here.
  if (!isReport(report) || (report.registered && stored === undefined)) {
    return problem(422, "invalid-report");
  }
  const number = (stored?.number ?? 0) + 1;
  const tag = `"${number}"`;
  void reports.set(server, { ...report, number, tag });
  const currentRefused = [...reports.values()].some(({ refused }) => refused.some(({ revision }) => revision === report.current));
  return { status: stored === undefined ? 201 : 200, tag, body: { newestApplied: 1, currentRefused } };
}

function answerReport(reports: Map<string, StoredReport>, { method, url = "", headers }: Readonly<IncomingMessage>, body: string): Answer {
  const server = /^\/serverReports\/([a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*)$/u.exec(url)?.[1];
  if (server === undefined || server.length > 253) {
    return problem(400, "malformed");
  }
  if (method === "PUT") {
    return putReport(reports, server, headers, body);
  }
  if (method !== "GET") {
    return problem(405, "method-not-allowed");
  }
  const stored = reports.get(server);
  return stored === undefined ? problem(404, "not-found") : { status: 200, tag: stored.tag, body: { registered: true } };
}

/**
 * Plays config-write for smtp-access: it stores the reports of the servers, and compares each call with contracts/server-reports.tsp.
 * The result gives the calls that break the contract.
 */
export function receiveReports(): () => readonly string[] {
  const reports = new Map<string, StoredReport>();
  const faults = new Set<string>();
  const answerCall = async (request: IncomingMessage, response: ServerResponse): Promise<void> => {
    const content = (await buffer(request)).toString();
    const { status, tag, body } = answerReport(reports, request, content);
    // A question for an unknown server, and an old number after a lost answer, follow the contract too.
    if (status >= 400 && status !== 404 && status !== 412) {
      void faults.add(`${status} ${endpointOf(request)} ${content}`);
    }
    void response.writeHead(status, { "Content-Type": status < 400 ? "application/json" : "application/problem+json", ...tag !== undefined && { ETag: tag } });
    void response.end(JSON.stringify(body));
  };
  void createServer((request, response) => {
    void answerCall(request, response);
  }).listen(20_081);
  // The name of the server is in compose.yaml.
  return () => reports.get("mail-1.f2.test")?.current === 1 ? [...faults] : ["No correct report says that mail-1.f2.test uses revision 1.", ...faults];
}
