import { mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect } from "@playwright/test";
import { logsOnce } from "./files.ts";
import { isEvent, parse } from "./logs.ts";
import { keptLogs, kubectl, presentServers, run, runOn, servers } from "./system.ts";

/** One log file of a container. */
interface LogFile {
  /** Namespace, pod and number of the pod, e.g. `f2_mta-in-0_c28c1dca-539a-4b5c-a47d-4291a35eb60f`. */
  readonly pod: string;
  readonly container: string;
  /** The lines as the program wrote them. */
  readonly lines: readonly string[];
}

/** The logs of all containers on each server, also of the removed pods of F2. */
export interface AllLogs {
  /** Has one file for each log file. */
  readonly folder: string;
  readonly files: readonly LogFile[];
}

/** Takes the prefix of Kubernetes away: `<time> <stream> <P or F> `. A long line has several parts with P, then one with F. */
function programLines(text: string): string[] {
  const lines: string[] = [];
  let start = "";
  for (const line of text.split("\n")) {
    const found = /^\S+ (?:stdout|stderr) (?<kind>[PF]) (?<content>.*)$/su.exec(line)?.groups;
    if (found !== undefined) {
      start += found["content"] ?? "";
      if (found["kind"] === "F") {
        void lines.push(start);
        start = "";
      }
    }
  }
  return start === "" ? lines : [...lines, start];
}

/** `pods/<pod>/<container>/<file>` for a pod that is there, `f2-kept/<pod>.<container>.<number>` for a kept file. */
function nameOf(path: string): Pick<LogFile, "pod" | "container"> {
  const [top, name = "", folder = ""] = path.split("/");
  const [pod = "", container = ""] = top === "pods" ? [name, folder] : name.split(".");
  return { pod, container };
}

/** Copies all logs from each server to the test runner. The names of the pods differ, so one folder is enough. */
export async function readAllLogs(): Promise<AllLogs> {
  const source = await mkdtemp(join(tmpdir(), "f2-node-logs-"));
  const folder = await mkdtemp(join(tmpdir(), "f2-logs-"));
  const script = `
    set -euo pipefail
    docker exec "$1" tar -c -C /var/log pods ${keptLogs.replace("/var/log/", "")} | tar -x -C "$2"`;
  void await Promise.all((await presentServers("all")).map(async (server) => {
    void await runOn(server, ["mkdir", "-p", keptLogs]);
    void await run("bash", ["-c", script, "bash", `f2-${servers[server].container}-1`, source]);
  }));
  // A kept file of a pod that is still there has two names. tar copies it as one file with two names too.
  const files = await Promise.all((await logsOnce(source)).map(async ({ path, text }) => {
    const lines = programLines(text);
    await writeFile(join(folder, path.replaceAll("/", "+")), lines.join("\n"));
    const { pod, container } = nameOf(path);
    return { pod, container, lines };
  }));
  void await run("rm", ["-rf", source]);
  return { folder, files };
}

/** The log of Kubernetes itself on each server since its start. The operator installs this program on a real server, so only the local one is correct. */
export async function nodeLog(): Promise<string[]> {
  const logs = await Promise.all((await presentServers("all")).map(async (server) =>
    await run("bash", ["-c", 'docker logs "$1" 2>&1', "bash", `f2-${servers[server].container}-1`])));
  return logs.flatMap((log) => log.split("\n"));
}

/** Envoy Gateway writes a line for a client that does not speak TLS. The HTTP library of Go makes this line, not Envoy Gateway. */
export async function causeWrongHandshake(): Promise<void> {
  const place = ["--namespace", "envoy-gateway-system"];
  const address = await kubectl(["get", "pod", ...place, "--selector", "control-plane=envoy-gateway", "--output", "jsonpath={.items[0].status.podIP}"]);
  await expect(runOn("f2", ["wget", "-T", "5", "-O", "-", `http://${address}:9443/`])).rejects.toThrow("400 Bad Request");
  await expect.poll(async () => await kubectl(["logs", ...place, "deployment/envoy-gateway", "--since=1m"]), { timeout: 10_000 })
    .toContain("TLS handshake error");
}

export async function removeCopy(logs: AllLogs): Promise<void> {
  void await run("rm", ["-rf", logs.folder]);
}

/** The lines of a container. `pod` is a part of the name of its pod. */
export function linesOf(logs: AllLogs, container: string, pod = ""): string[] {
  return logs.files.filter((file) => file.container === container && file.pod.includes(pod)).flatMap((file) => file.lines);
}

/** Each container that has no log file. */
export async function containersWithoutLog(logs: AllLogs): Promise<string[]> {
  const output = await kubectl([
    "get",
    "pods",
    "--all-namespaces",
    "--output",
    'jsonpath={range .items[*]}{range .spec.containers[*]}{.name}{" "}{end}{.metadata.namespace}_{.metadata.name}_{"\\n"}{end}',
  ]);
  return output.split("\n").filter((line) => line !== "").flatMap((line) => {
    const names = line.split(" ");
    const pod = names.pop() ?? "";
    return names
      .filter((name) => !logs.files.some((file) => file.container === name && file.pod.startsWith(pod)))
      .map((name) => `${pod}${name}`);
  });
}

/** A value as it can stand in a log: as it is, in a URL, in JSON, and in Base64, e.g. in a header. */
function formsOf(value: string): string[] {
  return [value, encodeURIComponent(value), JSON.stringify(value).slice(1, -1), Buffer.from(value).toString("base64")];
}

async function grep(logs: AllLogs, kind: "--fixed-strings" | "--extended-regexp", patterns: readonly string[]): Promise<string[]> {
  // Exit code 1: no line fits. The patterns come from stdin, so no list of processes shows a secret.
  const script = 'grep --recursive --line-number --text "$1" --file=- "$2" || [ $? -eq 1 ]';
  const output = await run("bash", ["-c", script, "bash", kind, logs.folder], { input: `${patterns.join("\n")}\n` });
  return output.split("\n").filter((line) => line !== "").map((line) => line.slice(logs.folder.length + 1));
}

/** Finds each line with one of these values. The answer has `<secret>` in the place of the value. */
export async function findValues(logs: AllLogs, values: readonly string[]): Promise<string[]> {
  const forms = [...new Set(values.flatMap((value) => formsOf(value)))].toSorted((a, b) => b.length - a.length);
  const lines = await grep(logs, "--fixed-strings", forms);
  return lines.map((line) => {
    let text = line;
    for (const form of forms) {
      text = text.replaceAll(form, "<secret>");
    }
    return text;
  });
}

/** Finds each line that fits one of these patterns of grep -E. The answer has only the start of each line. */
export async function findPatterns(logs: AllLogs, patterns: readonly string[]): Promise<string[]> {
  return (await grep(logs, "--extended-regexp", patterns)).map((line) => line.slice(0, 250));
}

/** The time of a JSON line in the format of RFC 3339, or an empty text. Each program has its own name for it. */
export function timeOf(line: string): string {
  const [entry] = parse(line);
  const time = entry?.["time"] ?? entry?.["timestamp"] ?? entry?.["start_time"];
  return typeof time === "string" ? time : "";
}

/** True if one line is a JSON object with this event and this value. */
export function hasEvent(lines: readonly string[], event: string, value: string): boolean {
  return lines.some((line) => line.includes(value) && parse(line).some((entry) => isEvent(entry, event)));
}
