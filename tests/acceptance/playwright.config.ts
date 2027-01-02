import { defineConfig } from "@playwright/test";
import { retryWaits } from "./lib/retry-waits.ts";

/** What each part checks, for the summary on GitHub. */
const subjects = {
  login: "Login through the identity provider, second factor, roles, sessions and logout",
  domains: "Domains and their settings in the admin UI and the settings API",
  accessibility: "WCAG rules on each page, with keyboard, small screens and screen reader texts",
  deliver: "Mail from the internet to the next hop of its domain, and rejected recipients",
  networks: "Open ports, separate networks, TLS versions and certificates",
  "server-networks": "Two mail servers: port 25 only on the own address, and a separate network for each proxy",
  filter: "Spam levels, hidden texts and links, messages that the filter cannot read, size limit",
  "failed-apply": "A settings change that fails: mail continues with the settings before it",
  helpers: "A stopped or frozen helper: no mail is accepted without its check",
  queue: "No accepted mail is lost after a restart, a crash or a missing next hop",
  "control-plane": "Mail without the control plane, and changes after a crash of its parts",
  load: "100 messages at the same time",
  logs: "No secret and no forged line in a log, and one format for the time",
} as const;
type Part = keyof typeof subjects;

/** Parts that do not stop or change a helper. They run in parallel. */
const parallelParts: readonly Part[] = ["login", "domains", "accessibility", "deliver", "networks", "server-networks"];

/** Parts that stop or change a helper, or that need the complete machine. They run one after the other, after the parallel parts. */
const serialParts: readonly Part[] = ["filter", "failed-apply", "helpers", "queue", "control-plane", "load"];

/** Reads the logs of all other parts, so it runs last. */
const lastPart: Part = "logs";

/** The parts of this run. Without names, all of them. `run.sh` sets the names. */
const names = (process.env["F2_PARTS"] ?? "").split(" ").filter((name) => name !== "");
const unknown = names.filter((name) => !Object.hasOwn(subjects, name));
if (unknown.length > 0) { throw new Error(`Unknown parts: ${unknown.join(", ")}`); }

function chosen(parts: readonly Part[]): readonly Part[] {
  return names.length === 0 ? parts : parts.filter((name) => names.includes(name));
}

const [parallel, serial, last] = [chosen(parallelParts), chosen(serialParts), chosen([lastPart])];

/** A project is one part: the file `<part>.spec.ts`. It starts after the parts in `after`. */
function part(name: Part, after: readonly string[]) {
  return { name, testMatch: `${name}.spec.ts`, dependencies: [...after], metadata: { subject: subjects[name] } };
}

/** Each part waits for the parallel parts and for the part before it. */
function chain(parts: readonly Part[]) {
  return parts.map((name, index) => part(name, [...parallel, ...parts.slice(0, index)]));
}

export default defineConfig({
  testDir: ".",
  forbidOnly: true,
  // A test that passes only at the second try is a fault.
  retries: 0,
  expect: { toPass: { intervals: retryWaits() } },
  reporter: [["list"], ["html", { open: "never" }], ["./lib/summary-reporter.ts"]],
  use: {
    trace: "retain-on-failure",
  },
  projects: [
    ...parallel.map((name) => part(name, [])),
    ...chain(serial),
    ...last.map((name) => part(name, [...parallel, ...serial])),
  ],
});
