import { X509Certificate } from "node:crypto";
import { expect, test } from "@playwright/test";
import { sendMail, sendMails } from "./lib/mail.ts";
import { reachable } from "./lib/reachable.ts";
import { kubectl, readSecret, run, runIn, runInNetworkOf, system, type Proxy, type TestClient } from "./lib/system.ts";
import { handshake, keyExchanges, keyOf, permittedGroups } from "./lib/tls.ts";

/** Changes the routes of a client, so only this file uses this client in the parallel parts. */
const client: TestClient = "client-2";

async function openPorts(...addresses: string[]): Promise<Record<string, number[]>> {
  const output = await runIn(client, ["node", "/tests/lib/scan-ports.ts", ...addresses], { timeout: 100_000 });
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- scan-ports.ts writes this value.
  return JSON.parse(output) as Record<string, number[]>;
}

async function route(action: "add" | "del", network: string): Promise<void> {
  void await runIn(client, ["busybox", "ip", "route", action, network, "via", system.mailAddress]);
}

test.describe("mail network", () => {
  test.describe.configure({ mode: "serial", timeout: 120_000 });

  test("only port 25 answers (FR-018, Q-34)", async () => {
    const open = await openPorts(system.mailAddress);
    expect(open).toEqual({ [system.mailAddress]: [25] });
  });

  test("a route through the node opens no port of the admin network or of a pod (FR-018)", async () => {
    const pods = await kubectl(["get", "pods", "--output", "jsonpath={.items[*].status.podIP}"]);
    const targets = [system.adminAddress, ...new Set(pods.split(" ").filter((address) => address !== ""))];
    const networks = [`${system.adminAddress}/32`, system.podNetwork, system.serviceNetwork];
    void await Promise.all(networks.map(async (network) => {
      await route("add", network);
    }));
    try {
      const open = await openPorts(...targets);
      expect(open).toEqual(Object.fromEntries(targets.map((address) => [address, []])));
    } finally {
      void await Promise.all(networks.map(async (network) => {
        await route("del", network);
      }));
    }
  });
});

/** What `smtp-access` gets from a port of `config-read`: the status line, or the error of the connection. */
async function answerOfConfigRead(port: number): Promise<string> {
  const address = await kubectl(["get", "pods", "--selector", "app=config-read", "--output", "jsonpath={.items[0].status.podIP}"]);
  // The program fails at each status that is not 2xx, but such a status is an answer too.
  const script = 'wget -S -T 5 -O /dev/null "$1" 2>&1 || true';
  return await runInNetworkOf("smtp-access", ["sh", "-c", script, "sh", `http://${address}:${port}/domains`]);
}

test.describe("pod network", () => {
  test("a part with a right to one port of config-read does not reach the port for the admin proxy", async () => {
    // The right of the mail server. Without this answer, the refusal below would prove nothing.
    expect(await answerOfConfigRead(8081)).toContain("HTTP/1.");
    const refused = await answerOfConfigRead(8443);
    expect(refused).not.toContain("HTTP/1.");
    // The mesh closes the connection. A busy computer does not always add ": Connection reset by peer".
    expect(refused).toContain("wget: error getting response");
  });
});

// The pages and the settings API work in the other tests. So with this refusal, the admin proxy uses HTTPS to each part.
test("no part behind the admin proxy answers plain HTTP", async () => {
  for (const part of ["admin-ui", "config-read", "config-write", "keycloak"]) {
    // oxlint-disable-next-line no-await-in-loop -- one part after the other.
    const address = await podAddress("f2", `app=${part}`);
    // oxlint-disable-next-line no-await-in-loop -- one part after the other.
    const answer = await runIn("node", ["sh", "-c", 'wget -S -T 5 -O /dev/null "$1" 2>&1 || true', "sh", `http://${address}:8443/`]);
    // The server of Go explains the fault with the status 400. Keycloak closes the connection.
    expect(answer, part).toMatch(/ 400 Bad Request|error getting response/u);
  }
});

/** Address of the first pod with a label. */
async function podAddress(namespace: string, label: string): Promise<string> {
  return await kubectl(["get", "pods", "--namespace", namespace, "--selector", label, "--output", "jsonpath={.items[0].status.podIP}"]);
}

/** Targets that take a connection from the node: the parts behind the proxies, and others that no proxy needs. */
async function targetsOfTheProxies(): Promise<Map<string, string>> {
  const [envoyGateway, dns, mesh, outside] = await Promise.all([
    podAddress("envoy-gateway-system", "control-plane=envoy-gateway"),
    podAddress("kube-system", "k8s-app=kube-dns"),
    podAddress("istio-system", "app=istiod"),
    runIn("next-hop-1", ["hostname", "-i"]),
  ]);
  const parts = { "mta-in": 25, "admin-ui": 8443, "config-read": 8443, "config-write": 8443, keycloak: 8443 };
  const behindProxies = await Promise.all(
    Object.entries(parts).map(async ([part, port]) => [part, `${await podAddress("f2", `app=${part}`)}:${port}`] as const),
  );
  return new Map([
    ...behindProxies,
    ["Envoy Gateway", `${envoyGateway}:18000`],
    ["Envoy Gateway, metrics", `${envoyGateway}:19001`],
    ["cluster DNS", `${dns}:53`],
    ["cluster DNS, metrics", `${dns}:9153`],
    ["control of the mesh", `${mesh}:15012`],
    ["Kubernetes API", `${system.adminAddress}:6443`],
    ["Kubernetes node", `${system.adminAddress}:10250`],
    ["server outside the cluster", `${outside.trim()}:1025`],
  ]);
}

test.describe("network of the proxies", () => {
  const ownParts: Record<Proxy, readonly string[]> = {
    "mail-proxy": ["mta-in"],
    "admin-proxy": ["admin-ui", "config-read", "config-write", "keycloak"],
  };
  for (const proxy of ["mail-proxy", "admin-proxy"] as const) {
    test(`the ${proxy} reaches only its parts, Envoy Gateway and the cluster DNS`, async () => {
      const targets = await targetsOfTheProxies();
      // Without these answers, the refusals below would prove nothing.
      expect(await reachable(targets, async (command) => await runIn("node", command))).toEqual([...targets.keys()]);
      const reached = await reachable(targets, async (command) => await runInNetworkOf(proxy, command));
      expect(reached).toEqual([...ownParts[proxy], "Envoy Gateway", "cluster DNS"]);
    });
  }
});

/** What `openssl s_client` writes about a connection. It also ends well if the server refuses the connection. */
const openssl = 'openssl s_client "$@" </dev/null 2>&1 || true';

/** Opens a TLS connection inside the pod of PostgreSQL. Its TLS comes before each rule about logins. */
async function postgresqlHandshake(groups: string): Promise<string> {
  const options = ["-starttls", "postgres", "-connect", "127.0.0.1:5432", "-groups", groups];
  return await kubectl(["exec", "postgresql-0", "--container", "postgresql", "--", "sh", "-c", openssl, "sh", ...options]);
}

test.describe("PostgreSQL", () => {
  test("permits only the hybrid key exchange and P-384 (Q-171)", async () => {
    const found = await keyExchanges(async (groups) => {
      const output = await postgresqlHandshake(groups);
      // OpenSSL writes the first line for a hybrid group, and the second one for a classic group.
      const group = /^(?:Negotiated TLS1\.3 group: |Peer Temp Key: (?:ECDH, )?)([\w-]+)/mu.exec(output)?.[1];
      if (group === undefined) {
        throw new Error(output);
      }
      return group;
    });
    expect(found).toEqual(permittedGroups);
  });

  test("has a certificate with a P-384 key (Q-172)", async () => {
    expect(keyOf(new X509Certificate(await postgresqlHandshake("X25519MLKEM768:P-384:P-256")))).toBe("ec secp384r1");
  });
});

/** Asks cert-manager for a login certificate, as `config-read` does. It gives the decision of the policies. */
async function decisionFor(curve: string): Promise<string> {
  const newKey = ["-newkey", "ec", "-pkeyopt", `ec_paramgen_curve:${curve}`, "-noenc", "-keyout", "/dev/null"];
  const request = await run("openssl", ["req", "-new", ...newKey, "-subj", "/CN=config-read"]);
  const object = {
    apiVersion: "cert-manager.io/v1",
    kind: "CertificateRequest",
    metadata: { generateName: "f2-test-" },
    spec: {
      request: Buffer.from(request).toString("base64"),
      issuerRef: { name: "database-ca", kind: "Issuer", group: "cert-manager.io" },
      duration: "1h",
      usages: ["digital signature", "client auth"],
    },
  };
  const account = "--as=system:serviceaccount:f2:config-read";
  const name = (await kubectl(["create", account, "--filename", "-", "--output", "name"], { input: JSON.stringify(object) })).trim();
  try {
    const conditions = "jsonpath={.status.conditions[*].type}";
    await expect.poll(async () => await kubectl(["get", name, "--output", conditions])).toMatch(/Approved|Denied/u);
    return (await kubectl(["get", name, "--output", conditions])).includes("Denied") ? "refused" : "permitted";
  } finally {
    void await kubectl(["delete", name]);
  }
}

test.describe("certificates", () => {
  for (const name of ["test-ca", "database-ca"]) {
    test(`the CA ${name} has a P-384 key (Q-172)`, async () => {
      expect(keyOf(new X509Certificate(await readSecret(name, String.raw`tls\.crt`)))).toBe("ec secp384r1");
    });
  }

  test("a login certificate gets no other key than P-384 (Q-172)", async () => {
    const curves = ["P-256", "P-384", "P-521"];
    const decisions = await Promise.all(curves.map(async (curve) => [curve, await decisionFor(curve)] as const));
    expect(Object.fromEntries(decisions)).toEqual({ "P-256": "refused", "P-384": "permitted", "P-521": "refused" });
  });
});

test.describe("port 25", () => {
  const session = { from: "sender@outside.example", recipients: [] };

  test("has a certificate with a P-384 key (Q-172)", async () => {
    const options = ["-starttls", "smtp", "-connect", `${system.mailAddress}:25`];
    const output = await runIn(client, ["sh", "-c", openssl, "sh", ...options]);
    expect(keyOf(new X509Certificate(output))).toBe("ec secp384r1");
  });

  test("prefers the hybrid key exchange (Q-23)", async () => {
    const [hybrid, classic] = await sendMails(
      [
        { ...session, startTls: { groups: "X25519MLKEM768:X25519" } },
        { ...session, startTls: { groups: "X25519" } },
      ],
      client,
    );
    expect(hybrid).toMatchObject({ tls: "TLSv1.3 X25519MLKEM768" });
    expect(classic).toMatchObject({ tls: "TLSv1.3 X25519" });
  });

  test("refuses TLS 1.1 (Q-15)", async () => {
    const result = await sendMail({ ...session, startTls: { version: "TLSv1.1" } }, client);
    expect(result.ehlo).toContain("STARTTLS");
    expect(result.error).toMatch(/protocol version/iu);
  });
});

test.describe("admin network", () => {
  const adminHosts = [system.adminHost, system.apiHost, system.loginHost];
  for (const host of adminHosts) {
    test(`${host} has a certificate for its name and uses TLS 1.3 (FR-019)`, async () => {
      const result = await handshake(host);
      expect(result.protocol).toBe("TLSv1.3");
    });

    test(`${host} permits only the hybrid key exchange and P-384 (Q-23, Q-171)`, async () => {
      const found = await keyExchanges(async (groups) => (await handshake(host, { ecdhCurve: groups })).keyExchange);
      expect(found).toEqual(permittedGroups);
    });

    test(`${host} has a certificate with a P-384 key (Q-172)`, async () => {
      expect((await handshake(host)).certificateKey).toBe("ec secp384r1");
    });

    test(`${host} refuses TLS 1.1 (Q-15)`, async () => {
      const old = handshake(host, {
        minVersion: "TLSv1.1",
        maxVersion: "TLSv1.1",
        ciphers: "DEFAULT@SECLEVEL=0",
      });
      await expect(old).rejects.toThrow(/protocol version/iu);
    });
  }
});
