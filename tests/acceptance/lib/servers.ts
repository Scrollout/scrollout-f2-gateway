import { keepLogs, run, type Server } from "./system.ts";

/** deploy/local/server.sh. compose.yaml puts it there. */
const script = "/etc/f2/server.sh";

/** Each command can end pods or their containers, and Kubernetes then deletes their logs. */
async function change(command: string, server: Server): Promise<void> {
  await keepLogs();
  // Longer than the wait of the script for a server that starts.
  void await run("bash", [script, command, server], { timeout: 200_000 });
}

/** The server loses the admin network, and keeps the mail network. */
export async function cutOffServer(server: Server): Promise<void> {
  await change("cut-off", server);
}

/** Ends the cut. It does nothing if there is none. */
export async function connectServer(server: Server): Promise<void> {
  await change("connect", server);
}

export async function switchOffServer(server: Server): Promise<void> {
  await change("switch-off", server);
}

/** Starts the server, and waits until Kubernetes uses it again. It does not wait for a server that is cut off. */
export async function switchOnServer(server: Server): Promise<void> {
  await change("switch-on", server);
}

/** Deletes the settings copy, and ends `smtp-access` if it runs. Kubernetes starts it again. */
export async function deleteSettingsCopy(server: Server): Promise<void> {
  await change("delete-copy", server);
}
