/** Names of the targets that take a connection, from their addresses with the port. The function runs the command in the network to test. */
export async function reachable(targets: ReadonlyMap<string, string>, runThere: (command: readonly string[]) => Promise<string>): Promise<string[]> {
  const script = `
    for target; do
      (timeout 5 busybox telnet "\${target%:*}" "\${target##*:}" </dev/null 2>&1 | grep -q "^Connected" && echo "$target") &
    done
    wait`;
  const answers = new Set((await runThere(["sh", "-c", script, "sh", ...targets.values()])).split("\n"));
  return [...targets].filter(([, address]) => answers.has(address)).map(([name]) => name);
}
