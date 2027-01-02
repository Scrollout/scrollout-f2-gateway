/**
 * Sends normal and hostile mail through the mail path, and compares each reply with the wanted one:
 * `check.ts <folder with the collections> <each nth message of them> <regular expression for the names>`.
 * Known refusals of normal mail, with their reasons, are in known-refusals.tsv.
 */
import { readFileSync, writeFileSync } from "node:fs";
import { accepted, gtube, spam, tooComplex } from "../lib/reply-texts.ts";
import { collections } from "./collections.ts";
import { hostileMail } from "./hostile.ts";
import { normalMail } from "./normal.ts";
import { repliesTo, waitForMailPath, type Level, type Message } from "./mail-path.ts";
import { MessageSettings, publishSettings, receiveReports } from "./other-services.ts";
import { summaryOf, type Difference, type Results } from "./summary.ts";
import { withoutResult, withoutSettings, type WithReply } from "./temporary.ts";

const levels: readonly Level[] = [1, 5, 10];

/** The words of the list for the replies of contracts/smtp-replies.md. */
function wordFor(reply: string): string {
  if (accepted.test(reply)) {
    return "250";
  }
  return { [spam]: "spam", [tooComplex]: "complex", [gtube]: "gtube" }[reply] ?? reply;
}

/** All replies as words. Some messages are on their way at the same time. */
async function sendAll(messages: readonly Message[], sessions: number): Promise<Map<string, string>[]> {
  const results: Map<string, string>[] = [];
  let next = 0;
  void await Promise.all(Array.from({ length: sessions }, async () => {
    for (let index = next++; index < messages.length; index = next++) {
      const message = messages[index];
      if (message !== undefined) {
        // oxlint-disable-next-line no-await-in-loop -- each session sends one message after the other.
        const replies = await repliesTo(message);
        results[index] = new Map([...replies].map(([level, reply]) => [String(level), wordFor(reply)]));
      }
    }
  }));
  return results;
}

/** Name of a message → its wanted words at levels 1, 5 and 10. */
function knownRefusals(): ReadonlyMap<string, readonly string[]> {
  const lines = readFileSync(new URL("known-refusals.tsv", import.meta.url), "utf8").split("\n");
  return new Map(lines.filter((line) => line !== "" && !line.startsWith("#")).map((line) => {
    const [name = "", ...rest] = line.split("\t");
    if (rest.length !== 4 || rest[3] === "") {
      throw new Error(`known-refusals.tsv: wrong line for ${name}`);
    }
    return [name, rest.slice(0, 3)];
  }));
}

/** The name of a source, e.g. "easy_ham". The files of a mailing list have one file for each month. */
const sourceOf = (name: string): string => (name.split("/")[0] ?? "").replace(/_\d{4}-\d{2}\.mail$/u, "");

function checkNormal(messages: readonly Message[], results: readonly ReadonlyMap<string, string>[]): Pick<Results, "sources" | "newRefusals" | "noLongerRejected"> {
  const known = knownRefusals();
  const sources = new Map<string, { name: string; messages: number; rejected: number[] }>();
  const newRefusals: Difference[] = [];
  const noLongerRejected: Difference[] = [];
  for (const [index, { name }] of messages.entries()) {
    const wanted = known.get(name) ?? levels.map(() => "250");
    const replies = levels.map((level) => results[index]?.get(String(level)) ?? "-");
    const source = sources.get(sourceOf(name)) ?? { name: sourceOf(name), messages: 0, rejected: levels.map(() => 0) };
    source.messages += 1;
    source.rejected = source.rejected.map((number, place) => number + (replies[place] === "250" || replies[place] === "-" ? 0 : 1));
    void sources.set(sourceOf(name), source);
    if (replies.some((word, place) => word !== "-" && word !== "250" && word !== wanted[place])) {
      void newRefusals.push({ name, replies, wanted });
    } else if (replies.some((word, place) => word !== "-" && word !== wanted[place])) {
      void noLongerRejected.push({ name, replies, wanted });
    }
  }
  return { sources: [...sources.values()], newRefusals, noLongerRejected };
}

function checkHostile(messages: readonly Message[], results: readonly ReadonlyMap<string, string>[]): Pick<Results, "hidden" | "delivered"> {
  const delivered: Difference[] = [];
  for (const [index, { name }] of messages.entries()) {
    const replies = levels.map((level) => results[index]?.get(String(level)) ?? "-");
    if (replies.some((word) => !["-", "spam", "complex", "gtube"].includes(word))) {
      void delivered.push({ name, replies, wanted: ["a refusal"] });
    }
  }
  const hidden = [["hostile/gtube", "the hidden test text GTUBE"], ["hostile/link", "a hidden phishing link"]].map(([prefix = "", what = ""]) => {
    const found = messages.filter(({ name }) => name.toLowerCase().startsWith(prefix));
    return { prefix, what, messages: found.length, levels: found[0]?.levels ?? [] };
  });
  return { hidden: hidden.filter(({ messages: number }) => number > 0), delivered };
}

function checkTemporary(messages: readonly WithReply[], results: readonly ReadonlyMap<string, string>[]): Results["temporary"] {
  const answered = messages.map(({ name, reply }, index) => ({ name, replies: levels.map((level) => results[index]?.get(String(level)) ?? "-"), wanted: [reply] }));
  return { messages: messages.length, wrong: answered.filter(({ replies, wanted }) => replies.some((reply) => reply !== "-" && reply !== wanted[0])) };
}

const lines = (list: readonly Difference[]): string => list.map(({ name, replies, wanted }) => `${name}\t${replies.join("\t")}\t(wanted: ${wanted.join(", ")})`).join("\n");
const total = (numbers: readonly number[]): number => numbers.reduce((sum, number) => sum + number, 0);

function print({ sources, hidden, newRefusals, delivered, noLongerRejected, temporary, seconds }: Results): void {
  const rejected = levels.map((level, place) => `${total(sources.map((source) => source.rejected[place] ?? 0))} at level ${level}`);
  console.log(`Normal mail: ${total(sources.map(({ messages }) => messages))} messages. Rejected: ${rejected.join(", ")}.`);
  console.log(`Hostile mail: ${total(hidden.map(({ messages }) => messages))} messages, each one must get a refusal.`);
  console.log(`Mail with a temporary reply: ${temporary.messages} messages.`);
  console.log(`Time: ${seconds} s.`);
  if (noLongerRejected.length > 0) {
    console.log(`\nNo longer rejected. Remove these lines from known-refusals.tsv:\n${lines(noLongerRejected)}`);
  }
  if (newRefusals.length > 0) {
    console.log(`\n${newRefusals.length} new refusals of normal mail:\n${lines(newRefusals)}`);
  }
  if (delivered.length > 0) {
    console.log(`\n${delivered.length} hostile messages without a refusal:\n${lines(delivered)}`);
  }
  if (temporary.wrong.length > 0) {
    console.log(`\n${temporary.wrong.length} messages without their temporary reply:\n${lines(temporary.wrong)}`);
  }
  if (newRefusals.length + delivered.length + temporary.wrong.length === 0) {
    console.log("\nNo new refusal of normal mail, each hostile message got a refusal, and each temporary reply is correct.");
  }
}

const isLarge = (message: Message): boolean => message.text.length > 5_000_000;

async function main(folder: string, step: number, wanted: RegExp): Promise<void> {
  // No next hop takes the mail.
  publishSettings(levels.map((level) => ({ domain: `level-${level}.example`, nextHop: { host: "mta-in", port: 9 }, spamLevel: level })));
  const reportFaults = receiveReports();
  const settings = new MessageSettings();
  settings.listen();
  await waitForMailPath();
  const start = Date.now();
  // The recipient in the header is only a text. The envelope decides the level.
  const recipient = "user@level-1.example";
  const normal = [...normalMail(recipient), ...collections(folder).filter((_, index) => index % step === 0)].filter(({ name }) => wanted.test(name));
  const hostile = hostileMail(recipient).filter(({ name }) => wanted.test(name));
  const noResult = withoutResult(recipient).filter(({ name }) => wanted.test(name));
  const noSettings = withoutSettings(recipient).filter(({ name }) => wanted.test(name));
  const all = [...noResult, ...hostile, ...normal];
  if (all.length + noSettings.length === 0) {
    throw new Error(`No message has a name like: ${wanted.source}`);
  }
  // Large messages one after the other, so each one has the complete memory of the filter.
  const large = all.filter((message) => isLarge(message));
  const small = all.filter((message) => !isLarge(message));
  const largeResults = await sendAll(large, 1);
  const smallResults = await sendAll(small, 30);
  const resultOf = new Map([...large.map((message, index) => [message, largeResults[index]] as const), ...small.map((message, index) => [message, smallResults[index]] as const)]);
  const resultsOf = (messages: readonly Message[]): ReadonlyMap<string, string>[] => messages.map((message) => resultOf.get(message) ?? new Map<string, string>());
  settings.goAway();
  const temporaryResults = [...resultsOf(noResult), ...await sendAll(noSettings, 30)];
  const report: Results = {
    levels, temporary: checkTemporary([...noResult, ...noSettings], temporaryResults), ...checkNormal(normal, resultsOf(normal)), ...checkHostile(hostile, resultsOf(hostile)), seconds: Math.round((Date.now() - start) / 1000),
  };
  print(report);
  writeFileSync("/output/summary.md", summaryOf(report));
  const faults = [
    ...settings.faults().map((fault) => `Rspamd breaks the contract of the message settings: ${fault}`),
    ...reportFaults().map((fault) => `smtp-access breaks the contract of the server reports: ${fault}`),
  ];
  if (faults.length > 0) {
    console.log(`\n${faults.join("\n")}`);
  }
  process.exit(report.newRefusals.length + report.delivered.length + report.temporary.wrong.length + faults.length > 0 ? 1 : 0);
}

await main(process.argv[2] ?? "", Number(process.argv[3] ?? "1"), new RegExp(process.argv[4] ?? "", "u"));
