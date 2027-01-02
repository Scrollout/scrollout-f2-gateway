// oxlint-disable max-lines -- one part of the acceptance tests is one file.
// oxlint-disable import/max-dependencies -- a story test uses most of the test library.
import { randomUUID } from "node:crypto";
import { setTimeout as sleep } from "node:timers/promises";
import { expect, test } from "@playwright/test";
import {
  adminUi,
  logInNewAdministrator,
  openDomain,
  openEntry,
  openNewDomain,
  saveAndWait,
  spamLevel,
} from "./lib/admin-ui.ts";
import { expectDelivery, expectReceived } from "./lib/clean-mail.ts";
import { afterManyPoints, hiddenForms, similarForms, singleCrInHeader, typesNotRead } from "./lib/hidden-text.ts";
import { largeForms, manySigns, mostReadings, overloads } from "./lib/large-mail.ts";
import { textLines } from "./lib/logs.ts";
import { openPage } from "./lib/pages.ts";
import { rawMail, receivedMails, removeLargeMail, sendMail, sendMails, type Mail } from "./lib/mail.ts";
import { messageNames, testMessage, type MessageName, type TestMessage } from "./lib/messages.ts";
import {
  cleanLine,
  clearHeaders,
  forms,
  gtubeAsOnlyText,
  gtubeInLongText,
  gtubeLine,
  hiddenText,
  manyLinks,
  messageAtLimit,
  normalParts,
  onlyTextInMail,
  partAfterText,
  partAlone,
  sameHeaderTwice,
  secondPartOfType,
  skippedText,
  textOfType,
  withoutBlankLine,
  wrongHeaders,
} from "./lib/mime.ts";
import { accepted, gtube, gtubeOrTooComplex, spam, spamOrTooComplex, tooComplex } from "./lib/replies.ts";
import { administratorApi, type DomainSettings, type SettingsApi } from "./lib/settings-api.ts";
import type { SmtpResult } from "./lib/smtp-client.ts";
import { kubectl, restartPart, startTimes, system } from "./lib/system.ts";

type Level = DomainSettings["spamLevel"];

const levels: readonly Level[] = [1, 5, 10];
const nextHop = "next-hop-1.f2.test:1025";

function newDomain(): string {
  return `s-${randomUUID().slice(0, 13)}.example`;
}

interface Sent extends TestMessage {
  readonly sender: string;
  readonly result: SmtpResult;
}

/** Sends a test message. Its sender is new, so a bounce to it is easy to find. */
async function sendTo(domain: string, name: MessageName, options: Partial<Mail> = {}): Promise<Sent> {
  const recipient = `user@${domain}`;
  const sender = `${randomUUID()}@outside.example`;
  const message = await testMessage(name, recipient);
  const result = await sendMail({ from: sender, recipients: [recipient], message: message.text, ...options });
  return { ...message, sender, result };
}

/** The message was not delivered, and its sender got no bounce (FR-035, Q-17). */
async function expectNotDelivered(domain: string, sent: Sent): Promise<void> {
  // A later message to the same domain arrived, so an accepted one would be there too.
  await expectDelivery(domain, "next-hop-1");
  expect(await receivedMails("next-hop-1", sent.id)).toHaveLength(0);
  expect(await receivedMails("outside-mail", sent.sender)).toHaveLength(0);
}

let api: SettingsApi;
const domains: Record<Level, string> = { 1: newDomain(), 5: newDomain(), 10: newDomain() };

test.beforeAll(async () => {
  test.setTimeout(90_000);
  api = await administratorApi();
  for (const level of levels) {
    // oxlint-disable-next-line no-await-in-loop -- one change after the other, as an administrator does.
    void await api.apply(domains[level], { nextHop, spamLevel: level });
  }
});

for (const level of levels) {
  /** research.md, R9: what each level does with each message. */
  const expected: Record<MessageName, Record<Level, string | RegExp>> = {
    clean: { 1: accepted, 5: accepted, 10: accepted },
    low: { 1: spam, 5: accepted, 10: accepted },
    high: { 1: spam, 5: spam, 10: accepted },
    gtube: { 1: gtube, 5: gtube, 10: gtube },
  };
  for (const name of messageNames) {
    const reply = expected[name][level];
    const isAccepted = reply instanceof RegExp;
    const requirements = name === "gtube" ? "2.1, FR-036, Q-08, Q-17" : "2.5, FR-035, FR-037, Q-17";
    test(`level ${level} ${isAccepted ? "delivers" : "rejects"} "${name}" (${requirements})`, async () => {
      const sent = await sendTo(domains[level], name);
      expect(sent.result.data).toEqual(isAccepted ? expect.stringMatching(reply) : reply);
      await (isAccepted ? expectReceived("next-hop-1", sent.id) : expectNotDelivered(domains[level], sent));
    });
  }
}

for (const level of levels) {
  test(`level ${level} finds GTUBE in each text part (2.1, FR-036)`, async () => {
    const domain = domains[level];
    for (const build of [gtubeAsOnlyText, gtubeInLongText]) {
      // oxlint-disable-next-line no-await-in-loop -- one message after the other gives one clear message.
      const { result } = await sendTo(domain, "clean", { message: build(`user@${domain}`) });
      expect.soft(result.data, build.name).toBe(gtube);
    }
  });
}

test("a message with its score exactly at the reject limit is rejected (FR-035, edge case)", async () => {
  const { id, text } = messageAtLimit();
  const { result } = await sendTo(domains[10], "clean", { from: "s@outside.example", message: text });
  // The weights belong to the version of Rspamd. With another score, this test needs another message.
  await expect
    .poll(async () => (await textLines("content-filter")).filter((line) => line.includes("rspamd_task_write_log") && line.includes(`<${id}>`)), { timeout: 10_000 })
    .toEqual([expect.stringContaining("[9.50/9.50]")]);
  expect(result.data).toBe(spam);
});

test("a message that the filter cannot read completely is rejected (FR-042, edge case)", async () => {
  test.setTimeout(90_000);
  const domain = domains[10];
  const recipient = `user@${domain}`;
  const messages = {
    "10,001 parts": forms.manyParts(recipient, 10_001),
    "70 levels of parts": forms.nestedParts(recipient, 70),
    "9,900 parts": forms.manyParts(recipient, 9900),
    "no end of the only multipart": forms.withoutEnd(recipient),
    "a space before the colon of a header": forms.spaceBeforeColon(recipient),
  };
  const replies: Record<string, string | undefined> = {};
  for (const [name, message] of Object.entries(messages)) {
    // oxlint-disable-next-line no-await-in-loop -- one large message after the other.
    replies[name] = (await sendTo(domain, "clean", { message })).result.data;
  }
  expect(replies).toEqual({
    "10,001 parts": tooComplex,
    "70 levels of parts": tooComplex,
    "9,900 parts": expect.stringMatching(accepted),
    "no end of the only multipart": expect.stringMatching(accepted),
    "a space before the colon of a header": expect.stringMatching(accepted),
  });
});

const spamLink = "http://admin:secret@203.0.113.7:8443/login";

for (const level of levels) {
  test(`level ${level} rejects a part that the filter does not read as text (FR-035, FR-036, FR-042, edge case)`, async () => {
    test.setTimeout(90_000);
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const texts = [gtubeLine, cleanLine, ...(level === 1 ? [`Verify your account now:\r\n${spamLink}`] : [])];
    const replies: Record<string, string | undefined> = {};
    for (const type of typesNotRead) {
      for (const text of texts) {
        for (const build of [textOfType, secondPartOfType]) {
          // oxlint-disable-next-line no-await-in-loop -- one message after the other.
          const { result } = await sendTo(domain, "clean", { message: build(recipient, type, text) });
          replies[`${build.name}, ${type}, ${text}`] = result.data;
        }
      }
    }
    expect(Object.keys(replies)).toHaveLength(typesNotRead.length * texts.length * 2);
    expect(replies).toEqual(Object.fromEntries(Object.keys(replies).map((name) => [name, tooComplex])));
  });
}

/** The replies to these messages, by name. At most 20 of them are on their way at the same time. */
async function repliesTo(domain: string, messages: ReadonlyMap<string, string>): Promise<Record<string, string | undefined>> {
  const all = [...messages];
  const replies: Record<string, string | undefined> = {};
  for (let start = 0; start < all.length; start += 20) {
    const some = all.slice(start, start + 20);
    // oxlint-disable-next-line no-await-in-loop -- the gateway permits 50 connections from one client.
    const results = await sendMails(some.map(([, message]) => ({ from: "sender@outside.example", recipients: [`user@${domain}`], message })));
    for (const [index, [name]] of some.entries()) {
      replies[name] = results[index]?.data;
    }
  }
  expect(Object.keys(replies)).toHaveLength(messages.size);
  return replies;
}

const phishing = `Verify your account now: ${spamLink}`;

for (const level of levels) {
  test(`level ${level} rejects text that the filter drops, but a mail program can show (FR-035, FR-036, FR-042, edge case)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map<string, string>();
    for (const text of [gtubeLine, phishing, cleanLine]) {
      for (const [name, part] of Object.entries(hiddenText)) {
        void messages.set(`${name}, alone, ${text}`, partAlone(recipient, part(text)));
        void messages.set(`${name}, after a text, ${text}`, partAfterText(recipient, part(text)));
      }
      void messages.set(`a part without the blank line, ${text}`, partAfterText(recipient, withoutBlankLine(text)));
    }
    const replies = await repliesTo(domain, messages);
    expect(replies).toEqual(Object.fromEntries([...messages.keys()].map((name) => [name, tooComplex])));
  });

  test(`level ${level} rejects headers of a part that are not valid (FR-035, FR-036, FR-042, edge case)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map<string, string>();
    const wanted: Record<string, unknown> = {};
    // Rspamd rejects GTUBE with its own reply, if it reads the text.
    for (const [text, reply] of [[gtubeLine, expect.stringMatching(gtubeOrTooComplex)], [phishing, tooComplex], [cleanLine, tooComplex]] as [string, unknown][]) {
      for (const [name, part] of Object.entries(wrongHeaders)) {
        for (const [place, message] of [["message", partAlone(recipient, part(text))], ["part", partAfterText(recipient, part(text))]] as const) {
          void messages.set(`${name}, in the header of the ${place}, ${text}`, message);
          wanted[`${name}, in the header of the ${place}, ${text}`] = reply;
        }
      }
    }
    expect(await repliesTo(domain, messages)).toEqual(wanted);
  });

  test(`level ${level} reads unusual headers with one meaning (FR-033, FR-036, edge case)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map<string, string>();
    const wanted: Record<string, unknown> = {};
    for (const [text, reply] of [[gtubeLine, gtube], [cleanLine, expect.stringMatching(accepted)]] as [string, unknown][]) {
      // At the other levels, the points of Rspamd for a repeated header already reject the message.
      for (const [name, part] of Object.entries(level === 10 ? { ...clearHeaders, ...sameHeaderTwice } : clearHeaders)) {
        for (const [place, message] of [["message", partAlone(recipient, part(text))], ["part", partAfterText(recipient, part(text))]] as const) {
          void messages.set(`${name}, in the header of the ${place}, ${text}`, message);
          wanted[`${name}, in the header of the ${place}, ${text}`] = reply;
        }
      }
    }
    expect(await repliesTo(domain, messages)).toEqual(wanted);
  });

  test(`level ${level} reads text that Rspamd skips (FR-035, FR-036, edge case)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    // The link has 6 points, so only level 1 rejects it.
    const texts: [string, unknown][] = [[gtubeLine, gtube], [cleanLine, expect.stringMatching(accepted)], ...(level === 1 ? [[phishing, spam] as [string, unknown]] : [])];
    const messages = new Map<string, string>();
    const wanted: Record<string, unknown> = {};
    for (const [text, reply] of texts) {
      for (const [name, part] of Object.entries(skippedText)) {
        void messages.set(`${name}, alone, ${text}`, partAlone(recipient, part(text)));
        wanted[`${name}, alone, ${text}`] = reply;
        void messages.set(`${name}, after a text, ${text}`, partAfterText(recipient, part(text)));
        wanted[`${name}, after a text, ${text}`] = reply;
      }
      void messages.set(`a mail with only text, alone, ${text}`, partAlone(recipient, onlyTextInMail(text)));
      wanted[`a mail with only text, alone, ${text}`] = reply;
      void messages.set(`a mail with only text, after a text, ${text}`, partAfterText(recipient, onlyTextInMail(text)));
      wanted[`a mail with only text, after a text, ${text}`] = reply;
    }
    expect(await repliesTo(domain, messages)).toEqual(wanted);
  });

  // research.md, R10: long lines, character sets, boundaries and joined lines.
  test(`level ${level} finds text in each form that a mail program can show (FR-035, FR-036, edge case)`, async () => {
    test.setTimeout(90_000);
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map<string, string>([["GTUBE after a rule with many points", afterManyPoints(gtubeLine)]]);
    const wanted: Record<string, unknown> = { "GTUBE after a rule with many points": gtube };
    const texts = level === 1 ? [gtubeLine, phishing] : [gtubeLine];
    for (const text of texts) {
      const reply: unknown = expect.stringMatching(text === gtubeLine ? gtubeOrTooComplex : spamOrTooComplex);
      for (const [name, part] of Object.values(hiddenForms).flatMap((group) => Object.entries(group))) {
        void messages.set(`${name}, alone, ${text}`, partAlone(recipient, part(text)));
        wanted[`${name}, alone, ${text}`] = reply;
        void messages.set(`${name}, after a text, ${text}`, partAfterText(recipient, part(text)));
        wanted[`${name}, after a text, ${text}`] = reply;
      }
    }
    expect(await repliesTo(domain, messages)).toEqual(wanted);
  });

  test(`level ${level} delivers clean text in similar forms (FR-033, edge case)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map(Object.entries(similarForms).flatMap(([name, part]) => [[`${name}, alone`, partAlone(recipient, part)], [`${name}, after a text`, partAfterText(recipient, part)]] as const));
    const replies = await repliesTo(domain, messages);
    expect(replies).toEqual(Object.fromEntries([...messages.keys()].map((name) => [name, expect.stringMatching(accepted)])));
  });

  test(`level ${level} delivers invitations, bounces, forwarded mail and attachments (FR-033)`, async () => {
    const domain = domains[level];
    const recipient = `user@${domain}`;
    const messages = new Map(Object.entries(normalParts).map(([name, parts]) => [name, partAfterText(recipient, ...parts)]));
    const replies = await repliesTo(domain, messages);
    expect(replies).toEqual(Object.fromEntries([...messages.keys()].map((name) => [name, expect.stringMatching(accepted)])));
  });
}

// research.md, R10, "Conversion to quoted-printable": Postfix changes the message after the check.
test("a next hop without 8BITMIME gets no text that the filter did not see (FR-035, FR-036, edge case)", async () => {
  const domain = newDomain();
  const recipient = `user@${domain}`;
  void await api.apply(domain, { nextHop: "next-hop-limited.f2.test:2525", spamLevel: 10 });

  // The conversion takes place, and changes a clean line into the line of the boundary.
  const id = randomUUID();
  const clean = partAlone(recipient, similarForms["a boundary with an equals sign and two digits"] ?? "")
    .replace("Subject: notes for the meeting", `Subject: ${id}`);
  const sent = await sendMail({ from: "sender@outside.example", recipients: [recipient], message: clean });
  expect(sent.data).toMatch(accepted);
  await expectReceived("next-hop-1", id);
  const [mail] = await receivedMails("next-hop-1", id);
  const received = await rawMail("next-hop-1", mail?.ID ?? "");
  expect(received).toContain("Content-Transfer-Encoding: quoted-printable\r\n");
  expect(received).toContain("caf=C3=A9");
  expect(received).toContain("\r\n--c=3D1\r\n");

  const messages = new Map(Object.entries(hiddenForms.conversion).map(([name, part]) => [name, partAlone(recipient, part(gtubeLine))]));
  const replies = await repliesTo(domain, messages);
  expect(replies).toEqual(Object.fromEntries([...messages.keys()].map((name) => [name, expect.stringMatching(gtubeOrTooComplex)])));
});

test("the next hop gets a space for a single CR in a header (FR-035, edge case)", async () => {
  const recipient = `user@${domains[1]}`;
  const id = randomUUID();
  const message = partAfterText(recipient, singleCrInHeader(gtubeLine)).replace("Subject: notes for the meeting", `Subject: ${id}`);
  const sent = await sendMail({ from: "sender@outside.example", recipients: [recipient], message });
  expect(sent.data).toMatch(accepted);
  await expectReceived("next-hop-1", id);
  const [mail] = await receivedMails("next-hop-1", id);
  const received = await rawMail("next-hop-1", mail?.ID ?? "");
  expect(received).toContain("X-Note: a Content-Type: text/plain\r\n");
  expect(received).not.toMatch(/\r(?!\n)/u);
});

test("a clean text of another type is delivered (FR-033, FR-042)", async () => {
  const domain = domains[1];
  const types = [undefined, "", "text", "text/plain charset=utf-8", "text/plain;", "foo/bar", "application/octet-stream", "message/rfc822"];
  for (const type of types) {
    const text = type === "message/rfc822" ? `Subject: notes\r\n\r\n${cleanLine}` : cleanLine;
    // oxlint-disable-next-line no-await-in-loop -- one message after the other.
    const { result } = await sendTo(domain, "clean", { message: textOfType(`user@${domain}`, type, text) });
    expect.soft(result.data, type ?? "no type").toMatch(accepted);
  }
});

test("the filter checks each link of a message, or rejects the message (FR-042, edge case)", async () => {
  test.setTimeout(240_000);
  const domain = domains[1];
  const recipient = `user@${domain}`;
  // With too many links, the filter takes a sample, and each start gives another one.
  for (const start of [1, 2, 3]) {
    // oxlint-disable no-await-in-loop -- one start after the other.
    await restartPart("content-filter");
    // The cluster needs a moment to send connections to the new pod.
    await expect(async () => {
      await expectDelivery(domain, "next-hop-1");
    }).toPass({ timeout: 30_000 });
    const replies: (string | undefined)[] = [];
    for (const message of [manyLinks(recipient, 9000, spamLink), manyLinks(recipient, 9000, "The end."), manyLinks(recipient, 10_100, "The end.")]) {
      void replies.push((await sendTo(domain, "clean", { message })).result.data);
    }
    // oxlint-enable no-await-in-loop
    expect.soft(replies, `start ${start}`).toEqual([spam, expect.stringMatching(accepted), tooComplex]);
  }
});

test("one control changes the result of the same message, without a restart (2.2, 2.3, 2.4, FR-011, FR-032, SC-004)", async ({ page }) => {
  test.setTimeout(60_000);
  const domain = newDomain();
  void await logInNewAdministrator(page);
  await openNewDomain(page, domain, nextHop);
  await spamLevel(page, 1).check();
  await saveAndWait(page, domain, "applied");
  const before = await startTimes();
  const rejected = await sendTo(domain, "low");
  expect(rejected.result.data).toBe(spam);

  await openDomain(page, domain);
  await expect(spamLevel(page, 1)).toBeChecked();
  await spamLevel(page, 10).check();
  await saveAndWait(page, domain, "applied");
  const delivered = await sendTo(domain, "low");
  expect(delivered.result.data).toMatch(accepted);
  await expectReceived("next-hop-1", delivered.id);
  expect(await receivedMails("next-hop-1", rejected.id)).toHaveLength(0);
  expect(await startTimes()).toBe(before);

  await expect((await openEntry(page, domain)).getByRole("cell", { name: /(?:^|\s)10$/u })).toBeVisible();
  expect((await api.changes(domain)).map((change) => change.newValues.spamLevel)).toEqual([10, 1]);
});

test("the control has three levels, and its help text names both risks (FR-011, FR-012)", async ({ page }) => {
  void await logInNewAdministrator(page);
  await openPage(page, `${adminUi}/domains/new`);
  const group = page.getByRole("radiogroup", { name: "Spam level" });
  await expect(group.getByRole("radio")).toHaveCount(3);
  // "Valid values": a new form shows 5.
  await expect(spamLevel(page, 1)).not.toBeChecked();
  await expect(spamLevel(page, 5)).toBeChecked();
  await expect(spamLevel(page, 10)).not.toBeChecked();
  await expect(group).toHaveAccessibleDescription(/\b1\b[^.]*\breject good mail\b/iu);
  await expect(group).toHaveAccessibleDescription(/\b10\b[^.]*\bmore spam\b/iu);
});

test("a message keeps the level with which it started (FR-038)", async () => {
  const domain = newDomain();
  void await api.apply(domain, { nextHop, spamLevel: 1 });
  const slow = sendTo(domain, "low", { pause: 10_000 });
  // The client needs a moment to start. The times below prove the order.
  await sleep(2000);
  const start = Date.now();
  void await api.apply(domain, { nextHop, spamLevel: 10 });
  const end = Date.now();
  const { result } = await slow;
  expect(result.recipientsAt, "the recipient came before the change").toBeLessThan(start);
  expect(result.dataAt, "the message came after the change").toBeGreaterThan(end);
  expect(result.data).toBe(spam);
  expect((await sendTo(domain, "low")).result.data).toMatch(accepted);
});

/** research.md, R10: a sign that adds at least 2 points. Without it, each message is under the limit of level 1. */
const signs = {
  plain: "Hello, my name is Anna.",
  // Only a filter that parses the HTML sees that the text and the target of the link differ.
  html: '<a href="http://other.example/login">https://www.bank.example/login</a>',
} as const;

test("only the pod network is local in the filter", async () => {
  // Rspamd merges its defaults into some settings, so this reads the result of the merge.
  const output = await kubectl(["exec", "daemonset/content-filter", "--", "rspamadm", "configdump", "--json", "options"]);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- format of rspamadm.
  const options = JSON.parse(output.slice(output.indexOf("{"))) as { readonly local_addrs: unknown };
  expect(options.local_addrs).toEqual([system.podNetwork]);
});

test("no check of the filter uses DNS (FR-040)", async () => {
  const domain = newDomain();
  void await api.apply(domain, { nextHop, spamLevel: 5 });
  for (const name of messageNames) {
    // oxlint-disable-next-line no-await-in-loop -- one message after the other.
    void await sendTo(domain, name);
  }
  const link = `From: <sender@outside.example>\r\nTo: <user@${domain}>\r\nContent-Type: text/html\r\n\r\n${signs.html}\r\n`;
  void await sendTo(domain, "clean", { message: link });
  // Rspamd writes one line with its result for each message.
  let results: string[] = [];
  await expect
    .poll(async () => {
      const lines = await textLines("content-filter");
      results = lines.filter((line) => line.includes("rspamd_task_write_log") && line.includes(`<user@${domain}>`));
      return results.length;
    }, { message: "one result for each message", timeout: 10_000 })
    .toBe(messageNames.length + 1);
  for (const result of results) {
    expect.soft(result).toContain("dns req: 0,");
    expect.soft(result).not.toMatch(/HFILTER_|RDNS_NONE|RDNS_DNSFAIL/u);
  }
});

/** Everything before the text of a message. It has no `Date` and no `Message-ID`. */
function startOf(type: keyof typeof signs, recipient: string): string {
  return [
    "From: Sender <sender@outside.example>",
    `To: <${recipient}>`,
    "Subject: large",
    "MIME-Version: 1.0",
    `Content-Type: text/${type}; charset=utf-8`,
    "",
    "",
  ].join("\r\n");
}

/** A message of this size in bytes, with one more line at its end. */
function largeMessage(type: keyof typeof signs, recipient: string, size: number, lastLine: string): string {
  const start = startOf(type, recipient);
  const line = "The meeting starts at ten, and each person brings one page of notes.\r\n";
  return `${start}${line.repeat(Math.floor((size - start.length - 100) / line.length))}${lastLine}\r\n`;
}

for (const type of ["plain", "html"] as const) {
  test(`the filter reads a ${type} message up to the size limit (FR-042)`, async () => {
    test.setTimeout(120_000);
    const domain = domains[1];
    const { result: small } = await sendTo(domain, "clean");
    // Postfix states its limit in the answer to EHLO (RFC 1870).
    const limit = Number(/^250[- ]SIZE (\d+)/mu.exec(small.ehlo)?.[1]);
    expect(limit).toBeGreaterThan(0);
    // The gateway adds some header lines, so the message stays 16 KB below the limit.
    const size = limit - 16_384;
    const replies: (string | undefined)[] = [];
    for (const lastLine of ["The end.", signs[type]]) {
      const message = largeMessage(type, `user@${domain}`, size, lastLine);
      expect(message.length).toBeGreaterThan(size - 1000);
      // oxlint-disable-next-line no-await-in-loop -- one large message after the other.
      const { result } = await sendTo(domain, "clean", { message, timeout: 60_000 });
      void replies.push(result.data);
    }
    expect(replies, "only the last line decides").toEqual([expect.stringMatching(accepted), spam]);
    await removeLargeMail("next-hop-1", domain);
  });
}

// research.md, R10: each Thai letter has one byte in the message and three bytes in the filter.
test("the filter reads the end of a large HTML text in each character set (FR-042)", async () => {
  test.setTimeout(120_000);
  const domain = domains[1];
  const recipient = `user@${domain}`;
  for (const [name, build] of Object.entries(largeForms)) {
    // oxlint-disable no-await-in-loop -- one large message after the other.
    const { result: clean } = await sendTo(domains[10], "clean", { message: build(recipient, "The end."), timeout: 60_000 });
    const { result: withLink } = await sendTo(domain, "clean", { message: build(recipient, phishing), timeout: 60_000 });
    // oxlint-enable no-await-in-loop
    expect.soft([clean.data, withLink.data], name).toEqual([expect.stringMatching(accepted), spam]);
  }
  // The header has the first domain, and only the envelope has the other one.
  await removeLargeMail("next-hop-1", domain);
});

// research.md, R22: Rspamd looks for a mail address at each "@", and this needs the most memory.
for (const [name, build] of Object.entries({ "many signs": manySigns, "the most readings": mostReadings })) {
  test(`the filter has enough memory for a large message with ${name} (FR-042, FR-033)`, async () => {
    test.setTimeout(120_000);
    const domain = domains[10];
    const { result } = await sendTo(domain, "clean", { message: build(`user@${domain}`), timeout: 60_000 });
    expect(result.data).toMatch(accepted);
    await removeLargeMail("next-hop-1", domain);
  });
}

// research.md, R10, "Limits against overload": they count for the complete message.
test("the filter rejects a message whose parts need too much memory together (FR-042, FR-033)", async () => {
  test.setTimeout(120_000);
  const domain = domains[10];
  const recipient = `user@${domain}`;
  const before = await startTimes("content-filter");
  for (const [name, build] of Object.entries(overloads)) {
    // oxlint-disable-next-line no-await-in-loop -- one large message after the other.
    const { result } = await sendTo(domain, "clean", { message: build(recipient, cleanLine), timeout: 60_000 });
    expect.soft(result.data, name).toBe(tooComplex);
  }
  expect(await startTimes("content-filter"), "the filter did not start again").toBe(before);
});

// research.md, R10: from 8,192 elements on, the filter no longer compares the text and the target of a link.
// A new version of Rspamd must not lower this limit.
test("the filter compares the text and the target of a link after 7,000 HTML elements (FR-042)", async () => {
  const domain = domains[1];
  // The empty subject brings the score just under the limit (4.8). The link has usual names, so only this comparison adds points.
  const from = "sender@outside.example";
  const start = startOf("html", `user@${domain}`).replace("Subject: large", "Subject:");
  const text = `${start}${"<p>Bring your notes.</p>\r\n".repeat(7000)}`;
  const link = '<a href="http://other.example.org/login">https://www.bank.example.com/login</a>';
  const { result: without } = await sendTo(domain, "clean", { from, message: `${text}The end.\r\n` });
  const { result: withLink } = await sendTo(domain, "clean", { from, message: `${text}${link}\r\n` });
  expect([without.data, withLink.data], "only the link decides").toEqual([expect.stringMatching(accepted), spam]);
});
