import { expect } from "@playwright/test";
import { kubectl, runIn, servers, type Container, type Server, type TestClient } from "./system.ts";
import type { SmtpRequest, SmtpResult } from "./smtp-client.ts";

/** Without the name of a server, the mail goes to the first one. */
export type Mail = Omit<SmtpRequest, "host"> & { readonly server?: Server };
export type NextHop = Extract<Container, "next-hop-1" | "next-hop-2" | "next-hop-plain" | "outside-mail">;

/** Sends messages to the gateway from a client on the mail network, all at the same time. */
export async function sendMails(mails: readonly Mail[], client: TestClient = "client-1"): Promise<SmtpResult[]> {
  const requests: SmtpRequest[] = mails.map(({ server = "f2", ...mail }) => ({ host: servers[server].mailAddress, ...mail }));
  const output = await runIn(client, ["node", "/tests/lib/smtp-client.ts"], {
    input: JSON.stringify(requests),
    timeout: 180_000,
  });
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- smtp-client.ts writes this value.
  return JSON.parse(output) as SmtpResult[];
}

export async function sendMail(mail: Mail, client: TestClient = "client-1"): Promise<SmtpResult> {
  const [result] = await sendMails([mail], client);
  if (result === undefined) {
    throw new Error("the mail client gave no result");
  }
  return result;
}

/** Postfix reads its settings again. Its running programs end after their work, and new ones start. */
export async function reloadMailServer(): Promise<void> {
  void await kubectl(["exec", "mta-in-0", "--", "postfix", "reload"]);
}

export interface ReceivedMail {
  readonly ID: string;
  readonly Subject: string;
  readonly To: readonly { readonly Address: string }[];
}

/** Asks the API of a receiving server from a client, because only the mail network reaches it. */
async function mailpit(server: NextHop, path: string, method = "GET", body?: unknown): Promise<string> {
  const script = `
    const [url, method, body] = process.argv.slice(1);
    const answer = await fetch(url, { method, body });
    if (!answer.ok) throw new Error(url + ": " + answer.status + " " + (await answer.text()));
    process.stdout.write(await answer.text());`;
  const url = `http://${server}:8025${path}`;
  const values = body === undefined ? [] : [JSON.stringify(body)];
  return await runIn("client-1", ["node", "--input-type=module", "--eval", script, url, method, ...values]);
}

/** The server rejects each recipient for good, or takes all of them again. */
export async function rejectRecipients(server: "next-hop-2", reject: boolean): Promise<void> {
  void await mailpit(server, "/api/v1/chaos", "PUT", { Recipient: { ErrorCode: 550, Probability: reject ? 100 : 0 } });
}

/** Messages with this text in a header or in the body that a server received, newest first. */
export async function receivedMails(server: NextHop, text: string): Promise<ReceivedMail[]> {
  const query = encodeURIComponent(`"${text}"`);
  const output = await mailpit(server, `/api/v1/search?limit=500&query=${query}`);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- format of the Mailpit API.
  return (JSON.parse(output) as { messages: ReceivedMail[] }).messages;
}

/** Waits for a large message to this domain, then deletes it. Many of them make each later search slow. */
export async function removeLargeMail(server: NextHop, domain: string): Promise<void> {
  const search = `/api/v1/search?query=${encodeURIComponent(`to:"${domain}" larger:1M`)}`;
  await expect
    .poll(async () => {
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- format of the Mailpit API.
      return (JSON.parse(await mailpit(server, search)) as { messages: unknown[] }).messages.length;
    }, { message: `${server} receives the large message`, timeout: 30_000 })
    .toBe(1);
  void await mailpit(server, search, "DELETE");
}

/** The complete message as the server received it. */
export async function rawMail(server: NextHop, id: string): Promise<string> {
  return await mailpit(server, `/api/v1/message/${id}/raw`);
}
