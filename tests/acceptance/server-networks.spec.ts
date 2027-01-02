import { expect, test } from "@playwright/test";
import { sendMails } from "./lib/mail.ts";
import { reachable } from "./lib/reachable.ts";
import { kubectl, runIn, runInNetworkOf, runOn, serverNames as names, servers, system, type Server } from "./lib/system.ts";

interface Target {
  readonly name: string;
  /** Address and port. */
  readonly address: string;
  /** This server can connect to the target. A server can always connect to its own pods, but not to those of the other one. */
  readonly control: Server;
}

function addressesOf(targets: readonly Target[]): Map<string, string> {
  return new Map(targets.map(({ name, address }) => [name, address]));
}

function isServer(name: string | undefined): name is Server {
  return name !== undefined && Object.hasOwn(servers, name);
}

/** One target for each running pod with a label. Its name has the server of the pod. */
async function podTargets(name: string, namespace: string, label: string, port: number): Promise<Target[]> {
  const format = 'jsonpath={range .items[*]}{.status.podIP} {.spec.nodeName}{"\\n"}{end}';
  const selection = ["--selector", label, "--field-selector", "status.phase=Running"];
  const output = await kubectl(["get", "pods", "--namespace", namespace, ...selection, "--output", format]);
  return output.trim().split("\n").map((line) => {
    const [address, server] = line.split(" ");
    if (address === undefined || !isServer(server)) {
      throw new Error(`${name} has no pod on a known server: "${line}"`);
    }
    return { name: `${name} on ${server}`, address: `${address}:${port}`, control: server };
  });
}

/** The parts and the other targets that the mail proxy of a server could try to reach. */
async function targetsFrom(server: Server, other: Server): Promise<Target[]> {
  const [outside, ...pods] = await Promise.all([
    runIn("next-hop-1", ["hostname", "-i"]),
    podTargets("mta-in", "f2", "app=mta-in", 25),
    ...["admin-ui", "config-read", "config-write", "keycloak"].map(async (part) => await podTargets(part, "f2", `app=${part}`, 8443)),
    podTargets("Envoy Gateway", "envoy-gateway-system", "control-plane=envoy-gateway", 18_000),
    podTargets("metrics of Envoy Gateway", "envoy-gateway-system", "control-plane=envoy-gateway", 19_001),
    podTargets("cluster DNS", "kube-system", "k8s-app=kube-dns", 53),
    podTargets("metrics of the cluster DNS", "kube-system", "k8s-app=kube-dns", 9153),
    podTargets("control of the mesh", "istio-system", "app=istiod", 15_012),
  ]);
  return [
    ...pods.flat(),
    { name: "Kubernetes API", address: `${system.adminAddress}:6443`, control: server },
    ...names.map((name) => ({ name: `Kubernetes node ${name}`, address: `${servers[name].adminAddress}:10250`, control: server })),
    { name: `port 25 of ${other}`, address: `${servers[other].mailAddress}:25`, control: server },
    { name: "server outside the cluster", address: `${outside.trim()}:1025`, control: server },
  ];
}

test.describe("port 25 of two servers", () => {
  test("each mail address has only port 25 open, and a mail server answers there", async () => {
    test.setTimeout(120_000);
    const addresses = names.map((name) => servers[name].mailAddress);
    const open = await runIn("client-1", ["node", "/tests/lib/scan-ports.ts", ...addresses], { timeout: 100_000 });
    expect(JSON.parse(open)).toEqual(Object.fromEntries(addresses.map((address) => [address, [25]])));

    // The proxy opens the port, also if no mail server is behind it.
    const results = await sendMails(names.map((server) => ({ server, from: "sender@outside.example", recipients: [] })));
    const greetings = results.map(({ greeting }) => greeting);
    expect(greetings).toEqual(addresses.map(() => `220 ${system.mailName} ESMTP`));
  });

  for (const name of names) {
    test(`port 25 of ${name} is open only on its mail address`, async () => {
      const { mailAddress, adminAddress } = servers[name];
      const targets: Target[] = [
        { name: "mail address", address: `${mailAddress}:25`, control: name },
        { name: "admin address", address: `${adminAddress}:25`, control: name },
        { name: "loopback address", address: "127.0.0.1:25", control: name },
        // Without this answer, the refusal of port 25 on the same address would prove nothing.
        { name: "admin address, Kubernetes node", address: `${adminAddress}:10250`, control: name },
      ];
      // From the server itself: its packet filter drops port 25 of the admin network, and would hide an open port.
      const open = await reachable(addressesOf(targets), async (command) => await runOn(name, command));
      expect(open).toEqual(["mail address", "admin address, Kubernetes node"]);
    });
  }
});

test.describe("network of the mail proxy of each server", () => {
  for (const [server, other] of [["f2", "f2-2"], ["f2-2", "f2"]] as const) {
    test(`the mail proxy of ${server} reaches only the mail server of ${server}, Envoy Gateway and the cluster DNS`, async () => {
      const targets = await targetsFrom(server, other);
      // Without these answers, the refusals below would prove nothing.
      const controls = await Promise.all(names.map(async (name) => {
        const own = targets.filter(({ control }) => control === name);
        return await reachable(addressesOf(own), async (command) => await runOn(name, command));
      }));
      expect(controls.flat().toSorted()).toEqual(targets.map(({ name }) => name).toSorted());

      const reached = await reachable(addressesOf(targets), async (command) => await runInNetworkOf("mail-proxy", command, server));
      // Envoy Gateway on the other server also proves that the network between the servers works.
      const permitted = [`mta-in on ${server}`, "Envoy Gateway on f2", "Envoy Gateway on f2-2", "cluster DNS on f2"];
      expect(reached.toSorted()).toEqual(permitted.toSorted());
    });
  }
});
