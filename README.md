# Scrollout F2

> **For test systems only.** This version has no malware scan and no sender authentication. Do not use it to protect real mailboxes.

Scrollout F2 is an email gateway. There is no release yet.

## Needs

- Linux with Docker, Docker Compose and `make`.
- All other tools run in containers with fixed versions.

## Commands

| Command | Effect |
|---|---|
| `make start` | Builds and starts the complete system on this machine. `LAN_ADDRESS=<address of this machine>` lets browsers on other computers reach it. `MAIL_SERVERS=2` starts a second mail server. |
| `make stop` | Stops the system and keeps all data |
| `make remove` | Stops the system and deletes all data. It asks first. |
| `make check` | Runs static analysis, contract checks and the fast tests, and shows their coverage, which must be at least 90%. It compares the API contracts with `main` on GitHub, or with `BASE=<commit>`. |
| `make test` | Runs only the Go tests, without the other checks |
| `make mutation-check` | Changes one condition of the Go code at a time and checks that a test fails. It needs minutes. `BASE=<commit>` checks only the lines that are new since then. |
| `make acceptance` | Runs all acceptance tests. `PART=<name>` runs one part, `PART="<name> <name>"` several. The part `server-networks` needs `make start MAIL_SERVERS=2`, and so does a run without `PART`. |
| `make filter-check` | Sends about 7,600 normal and hostile messages to the filter and compares each reply. `STEP=40` takes only each 40th message of the public collections. |
| `make send TO=<address> MESSAGE=<name>` | Sends one test message: `clean`, `low`, `high` or `gtube` |

`make test`, `make acceptance` and `make filter-check` can run only the relevant tests. Give a regular expression for their names:

| Command | Runs |
|---|---|
| `make test TEST=CircuitBreaker` | The Go tests with this name, and only in their modules |
| `make acceptance PART=queue TEST=FR-058` | The acceptance tests of one requirement in one part |
| `make filter-check TEST="^hostile/"` | Only the hostile messages |

Each other check also runs alone, e.g. `make check-chart`.

## Directories

| Directory | Content |
|---|---|
| `contracts/` | HTTP contracts: TypeSpec sources and the OpenAPI files made from them |
| `docs/` | [Problems](docs/problems.md): each type of error of the APIs |
| `config-api/` | Settings API and the worker that applies changes |
| `smtp-access/` | Answers the mail server and the filter with the settings in use |
| `admin-ui/` | Web pages for the administrator |
| `mta-in/` | Mail server (Postfix) |
| `content-filter/` | Filter (Rspamd) |
| `keycloak/` | Realm and login pages of the optional identity provider |
| `log-filter/` | Removes times in a wrong format from the logs of some platform programs |
| `deploy/` | Helm chart, platform versions and the local test system |
| `tools/` | Fixed versions of the Go tools, the check scripts, and a checker for ignored values in TypeScript, JavaScript and Lua |
| `tests/acceptance/` | Tests of the complete system |

The Go code that several services use is in the repository [scrollout-f2-shared](https://github.com/Scrollout/scrollout-f2-shared).

## License

[MIT](LICENSE)
