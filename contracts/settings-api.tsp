import "@typespec/http";
import "@typespec/openapi";
import "./common.tsp";

using TypeSpec.Http;
using TypeSpec.OpenAPI;

/**
 * Settings of the gateway. The admin UI and scripts use this API with the same checks.
 *
 * - The proxy sends GET, HEAD and OPTIONS to `config-read`, all other methods to `config-write`.
 * - Version 0.x: the contract can still change (SemVer 2.0.0, item 4). Version 1.0.0 comes with the first release of F2 and states its deprecation period.
 * - Each call takes and passes on `traceparent` and `tracestate` (W3C Trace Context).
 * - The API takes no cookie.
 */
@service(#{ title: "Scrollout F2 settings API" })
@info(#{
  version: "0.2.0",
  contact: #{
    name: "Scrollout F2",
    url: "https://github.com/Scrollout/scrollout-f2-gateway",
  },
  license: #{
    name: "MIT",
    url: "https://github.com/Scrollout/scrollout-f2-gateway/blob/main/LICENSE",
  },
})
@tagMetadata("users", #{ description: "The caller" })
@tagMetadata(
  "servers",
  #{
    description: "Mail servers of the gateway, their registration and removal",
  }
)
@tagMetadata(
  "domains",
  #{ description: "Hosted domains with their values in use" }
)
@tagMetadata(
  "changes",
  #{ description: "Who changed what and when, and the result" }
)
@server(
  "https://{apiHost}",
  "Admin network",
  {
    apiHost: string = "api.f2.test",
  }
)
@useAuth(Administrator)
namespace ScrolloutF2.SettingsApi;

/**
 * Access token of the identity provider. `config-api` checks the signature, `iss`, `aud`, `exp` and the role.
 * The claim `sub` is necessary (RFC 9068, section 2.2). Without a value in it, the answer is `401`, because no record could name the person.
 * Issuer, audience, name of the role claim and value of the role are configuration.
 */
model Administrator is BearerAuth;

// ---------- Values ----------

/** Complete mail domain name in ASCII form. The server also checks each label: 1 to 63 letters, digits or hyphens, no hyphen at its start or end. The last label is not only digits. */
@minLength(3)
@maxLength(253)
@example("a.example")
scalar DomainName extends string;

/**
 * Host name, IPv4 or IPv6 address with an optional port. IPv6 with a port needs brackets.
 * The answer leaves out port 25.
 * The last label of a new host name is not a number, also not in hexadecimal form, for example `0x7f000001`. An answer can have such a name from before this rule.
 */
@minLength(1)
@maxLength(261)
@example("mail.a.example:2525")
scalar NextHop extends string;

/** A later version can add values. A client shows an unknown value as text. */
enum ApplyResult {
  waiting,

  /** At least one server uses the change. `missingServers` names the others. */
  appliedInPart,

  applied,
  failed,
}

enum ChangeAction {
  add,
  change,
}

enum Role {
  Administrator,
}

enum DomainField {
  domain,
  nextHop,
  spamLevel,
}

enum ValueFault {
  required,
  notADomainName: "not-a-domain-name",
  notANextHop: "not-a-next-hop",
  portOutOfRange: "port-out-of-range",
  isTheGateway: "is-the-gateway",
  notAnOfferedLevel: "not-an-offered-level",
}

// ---------- Resources ----------

model DomainValues {
  nextHop: NextHop;
  spamLevel: SpamLevel;
  ...Record<never>;
}

model Domain {
  domain: DomainName;
  nextHop: NextHop;
  spamLevel: SpamLevel;
  ...Record<never>;
}

model LastChange {
  revision: RevisionNumber;
  result: ApplyResult;
  ...Record<never>;
}

model DomainListItem {
  domain: DomainName;
  nextHop: NextHop;
  spamLevel: SpamLevel;
  lastChange: LastChange;
  ...Record<never>;
}

model DomainList {
  domains: DomainListItem[];
  ...Record<never>;
}

model Actor {
  issuer: string;
  subject: string;
  name: string;
  ...Record<never>;
}

model Change {
  revision: RevisionNumber;
  changedAt: utcDateTime;
  actor: Actor;
  domain: DomainName;
  action: ChangeAction;

  /** Absent for the action `add`. */
  oldValues?: DomainValues;

  newValues: DomainValues;
  result: ApplyResult;

  /** Fixed code of the first stored refusal, only with the result `failed`, for example `cannotStoreRevision`. */
  reason?: string;

  /** Only with the result `failed`: each server that refused the change before it failed. Absent for a change from before version 0.2.0. */
  refusedBy?: ServerName[];

  /**
   * Registered servers that did not confirm the change and did not refuse it, sorted by name.
   * Always with `appliedInPart`. With `waiting`, only from 60 seconds after the save on, and without the servers that use a newer revision.
   */
  missingServers?: ServerName[];

  finishedAt?: utcDateTime;
  ...Record<never>;
}

model ChangeList {
  changes: Change[];
  ...Record<never>;
}

/** Settings that a server uses, from its last report. A later version can add values. */
enum ServerSettings {
  /** The newest applied revision, or a newer one that has not failed and that no server refused. */
  newest,

  /** A revision that is lower than the newest applied one. */
  older,

  /** A revision that failed or that a server refused. */
  failed,

  /** The server has no settings that it can use, for example because the site has none yet. */
  none,
}

model Server {
  name: ServerName;
  registeredAt: utcDateTime;
  reportedAt: utcDateTime;
  settings: ServerSettings;

  /** Revision in use. Absent with the value `none`. */
  revision?: RevisionNumber;

  ...Record<never>;
}

model ServerList {
  servers: Server[];
  ...Record<never>;
}

enum ServerEventType {
  serverRegistered,
  serverRemoved,
}

enum ServerEventOutcome {
  success,
}

/** One audit entry. It never changes. */
model ServerAuditEntry {
  /** Grows with each entry. */
  number: int64;

  type: ServerEventType;
  server: ServerName;
  occurredAt: utcDateTime;

  /**
   * Address that opened the connection: of the server, or of the client that called this API.
   * For a removal on a page of the admin UI, it is the address of the admin UI. Its log has the address of the administrator.
   */
  sourceAddress: string;

  outcome: ServerEventOutcome;

  /** Only with `serverRemoved`: the administrator. */
  actor?: Actor;

  ...Record<never>;
}

model ServerAuditEntryList {
  serverAuditEntries: ServerAuditEntry[];
  ...Record<never>;
}

model User {
  name: string;
  roles: Role[];
  ...Record<never>;
}

model ValueError {
  field: DomainField;
  code: ValueFault;

  /** The problem and the solution in plain words. */
  detail: string;
}

model ValidationProblem extends Problem {
  @minItems(1) errors: ValueError[];
}

// ---------- Answers ----------

/** The request succeeded. */
model Found<T> {
  @statusCode _: 200;
  @header cacheControl: "no-store";
  @body body: T;
}

/** The domain. */
model FoundDomain {
  ...Found<Domain>;

  /** Number of the revision that last changed these values and has not failed. A strong tag, for example `"1766757600000000"`. */
  @header("ETag") eTag: string;
}

/** The server. */
model FoundServer {
  ...Found<Server>;

  /** Number of the last report. A strong tag. Each new report changes it. */
  @header("ETag") eTag: string;
}

/** The server is not on the server list any more. */
model Removed {
  @statusCode _: 204;
}

/** The server sent a new report (`server-reported`). Nothing is removed. */
model ServerReported {
  @statusCode _: 412;
  ...ProblemBody;
}

/** Stored. Read the address in `Location` until the result is final. */
model Stored {
  @statusCode _: 202;

  /** Address of the change, for example `/changes/1766757600000000`. */
  @header location: UriReference;

  @body change: Change;
}

/** The request is not valid HTTP or JSON, or has an unknown field. A known field of the body with a wrong value gets `422`. */
model Malformed {
  @statusCode _: 400;
  ...ProblemBody;
}

/** No valid token. Nothing is stored. */
model Unauthenticated {
  @statusCode _: 401;
  @header wwwAuthenticate: string;
  ...ProblemBody;
}

/** The caller does not have the role Administrator. Nothing is stored. */
model RoleMissing {
  @statusCode _: 403;
  ...ProblemBody;
}

/**
 * With `If-Match`: another person changed the domain (`domain-changed`).
 * With `If-None-Match`: the domain exists (`domain-exists`). Nothing is stored.
 */
model PreconditionFailed {
  @statusCode _: 412;
  ...ProblemBody;
}

/** The body is too large. Nothing is stored. */
model TooLarge {
  @statusCode _: 413;
  ...ProblemBody;
}

/** The body is not `application/json`. Nothing is stored. */
model UnsupportedMediaType {
  @statusCode _: 415;
  ...ProblemBody;
}

/** A value breaks a rule, has the wrong JSON type, for example the spam level `"high"`, or is missing. `errors` names each field. Nothing is stored. */
model InvalidValues {
  @statusCode _: 422;
  ...ProblemBody<ValidationProblem>;
}

/** The request does not state its precondition. Nothing is stored. */
model PreconditionRequired {
  @statusCode _: 428;
  ...ProblemBody;
}

alias AccessErrors = Unauthenticated | RoleMissing | OtherError;

// ---------- Operations ----------

@route("/users/me")
@tag("users")
interface Users {
  /** The caller of this request. The admin UI asks this on each page. */
  @operationId("getCurrentUser") @get getCurrentUser():
    | Found<User>
    | AccessErrors;
}

@route("/domains")
@tag("domains")
interface Domains {
  /** All hosted domains with the values in use and the last change of each, sorted by name. */
  @operationId("listDomains") @get listDomains():
    | Found<DomainList>
    | AccessErrors;

  /** The values in use of one domain. Values of a failed change are not here. Upper and lower case are equal. */
  @operationId("getDomain") @get getDomain(
    /** Name of the hosted domain. */
    @path domain: DomainName,
  ): FoundDomain | NotFound | AccessErrors;

  /**
   * Add a domain or change its values. Stores one new revision.
   *
   * - Add: send `If-None-Match: *`.
   * - Change: send `If-Match` with the `ETag` of the domain.
   * - Neither: `428`. Both, or a list of tags, or `If-Match: *`: `400`.
   */
  @operationId("putDomain") @put putDomain(
    /** Name of the hosted domain. */
    @path domain: DomainName,

    /** Only to change a domain: its `ETag`. */
    @header ifMatch?: string,

    /** Only to add a domain. */
    @header ifNoneMatch?: "*",

    @body values: DomainValues,
  ):
    | Stored
    | Malformed
    | NotFound
    | PreconditionFailed
    | TooLarge
    | UnsupportedMediaType
    | InvalidValues
    | PreconditionRequired
    | AccessErrors;
}

@route("/changes")
@tag("changes")
interface Changes {
  /** Change records of one domain, newest first. Empty if the domain never had a change. */
  @operationId("listChanges") @get listChanges(
    /** Name of the domain. */
    @query domain: DomainName,

    /** The highest number of changes in the answer. */
    @query
    @minValue(1)
    @maxValue(100)
    pageSize?: int32 = 20,

    /** Only changes with a lower revision number. */
    @query before?: RevisionNumber,
  ): Found<ChangeList> | Malformed | AccessErrors;

  /** Who, what and when of one change, and its result. */
  @operationId("getChange") @get getChange(
    /** Number of the revision that the change stored. */
    @path revision: RevisionNumber,
  ): Found<Change> | NotFound | AccessErrors;
}

@route("/servers")
@tag("servers")
interface Servers {
  /** All registered servers, sorted by name. */
  @operationId("listServers") @get listServers():
    | Found<ServerList>
    | AccessErrors;

  /** One registered server. `404` for a removed one. */
  @operationId("getServer") @get getServer(
    /** Name of the server. */
    @path server: ServerName,
  ): FoundServer | NotFound | AccessErrors;

  /**
   * Remove a server that is switched off for good. A server that still runs registers again when it connects.
   *
   * - Send `If-Match` with the `ETag` of the server. Without it: `428`. A list of tags, or `*`: `400`.
   * - The server sent a report since then: `412`.
   * - The server is already removed: `404`, and no second audit entry.
   */
  @operationId("deleteServer") @delete deleteServer(
    /** Name of the server. */
    @path server: ServerName,

    /** The `ETag` of the server. */
    @header ifMatch?: string,
  ):
    | Removed
    | Malformed
    | NotFound
    | ServerReported
    | PreconditionRequired
    | AccessErrors;
}

@route("/serverAuditEntries")
@tag("servers")
interface ServerAuditEntries {
  /** Registrations and removals, newest first. */
  @operationId("listServerAuditEntries") @get listServerAuditEntries(
    /** Only entries of this server. */
    @query server?: ServerName,

    /** The highest number of entries in the answer. */
    @query
    @minValue(1)
    @maxValue(100)
    pageSize?: int32 = 20,

    /** Only entries with a lower number. */
    @query before?: int64,
  ): Found<ServerAuditEntryList> | Malformed | AccessErrors;
}
