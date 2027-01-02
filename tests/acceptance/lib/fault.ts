import { kubectl, runIn, runOn, startPart, stopPart, type Server } from "./system.ts";

/** The settings copy of `smtp-access` on each server. */
const folders = ["/var/lib/f2/settings-copy", "/var/lib/f2/settings-copy/revisions"];

/** A real disk fault: each write of `smtp-access` fails, so this server refuses each new revision. */
export async function breakSettingsDisk(server: Server = "f2"): Promise<void> {
  void await runOn(server, ["chattr", "+i", ...folders]);
}

/** Ends the fault. It does nothing if there is none. */
export async function repairSettingsDisk(server: Server = "f2"): Promise<void> {
  void await runOn(server, ["chattr", "-i", ...folders]);
}

const [copy] = folders;

/** Removes the settings copy, as on a new mail server. `smtp-access` must not run. */
export async function removeSettingsCopy(server: Server = "f2"): Promise<void> {
  void await runOn(server, ["sh", "-c", `rm -rf ${copy}/revisions ${copy}/current.json`]);
}

const earlierCopy = "/var/lib/f2/earlier-settings-copy";

/** Keeps the settings copy of now for `returnToEarlierSettings`. */
export async function keepSettingsCopy(server: Server = "f2"): Promise<void> {
  void await runOn(server, ["sh", "-c", `rm -rf ${earlierCopy} && cp -a ${copy} ${earlierCopy}`]);
}

/** `smtp-access` uses the kept settings of this server again. Without `config-read`, it gets no newer ones. */
export async function returnToEarlierSettings(server: Server = "f2"): Promise<void> {
  await stopPart("config-read");
  await stopPart("smtp-access");
  await removeSettingsCopy(server);
  void await runOn(server, ["sh", "-c", `cp -a ${earlierCopy}/. ${copy}/ && rm -rf ${earlierCopy}`]);
  await startPart("smtp-access");
}

/** Changes one byte in the content of each revision of the copy. `smtp-access` must not run. */
export async function damageSettingsCopy(server: Server = "f2"): Promise<void> {
  const change = 'printf "#" | dd of="$file" bs=1 seek=100 conv=notrunc 2>/dev/null';
  void await runOn(server, ["sh", "-c", `for file in ${copy}/revisions/*.json; do ${change} || exit 1; done`]);
}

const queue = "/var/lib/f2/mail-queue";

/** A real full disk: the mail queue is on a small file system with less space than one message can need. */
export async function fillQueueDisk(): Promise<void> {
  await stopPart("mta-in");
  void await runIn("node", ["sh", "-c", `mount -t tmpfs -o size=30m,mode=755 tmpfs ${queue}`]);
  await startPart("mta-in");
}

/** Brings the queue of before the fault back. It does nothing if there is no fault. */
export async function freeQueueDisk(): Promise<void> {
  const isMounted = `grep -q ' ${queue} ' /proc/mounts`;
  const state = await runIn("node", ["sh", "-c", `${isMounted} && echo full || true`]);
  if (state.trim() === "full") {
    await stopPart("mta-in");
    void await runIn("node", ["umount", queue]);
    await startPart("mta-in");
  }
}

const slowCheck = "slow-check";
const rulesFile = "rspamd.local.lua";

/** Changes the pod of the filter. Kubernetes merges both lists by their keys, so all other entries stay. */
async function patchFilter(volume: object, mount: object): Promise<void> {
  const pod = {
    volumes: [{ name: slowCheck, ...volume }],
    containers: [{ name: "content-filter", volumeMounts: [{ mountPath: `/etc/rspamd/${rulesFile}`, ...mount }] }],
  };
  void await kubectl(["patch", "daemonset/content-filter", "--patch", JSON.stringify({ spec: { template: { spec: pod } } })]);
}

/** Gives the filter one more check, which never ends. */
export async function addSlowCheck(): Promise<void> {
  /** The mail port of the filter waits for a request that never comes. So this check does not end by itself. */
  const slowRule = `
  local tcp = require "rspamd_tcp"
  local function wait(task)
    tcp.request({ task = task, host = "127.0.0.1", port = 11332, timeout = 60, callback = function() wait(task) end })
  end
  rspamd_config:register_symbol({ name = "SLOW_CHECK", type = "normal", callback = wait })`;
  await stopPart("content-filter");
  void await kubectl(["create", "configmap", slowCheck, `--from-literal=${rulesFile}=${slowRule}`]);
  await patchFilter({ configMap: { name: slowCheck } }, { name: slowCheck, subPath: rulesFile });
  await startPart("content-filter");
}

/** Removes this check. It does nothing if there is none. */
export async function removeSlowCheck(): Promise<void> {
  const found = await kubectl(["get", "configmap", slowCheck, "--ignore-not-found", "--output", "name"]);
  if (found.trim() !== "") {
    await stopPart("content-filter");
    await patchFilter({ $patch: "delete" }, { $patch: "delete" });
    void await kubectl(["delete", "configmap", slowCheck]);
    await startPart("content-filter");
  }
}
