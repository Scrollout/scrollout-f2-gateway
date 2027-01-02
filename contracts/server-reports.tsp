import "@typespec/http";
import "@typespec/openapi";
import "./common.tsp";

using TypeSpec.Http;
using TypeSpec.OpenAPI;

/**
 * Internal calls from `smtp-access` to `config-write`, port 8081. No proxy exposes them, and only `smtp-access` may call them.
 *
 * - The control plane never opens a connection to a server.
 * - Each call takes and passes on `traceparent` and `tracestate` (W3C Trace Context).
 * - The mesh checks the caller by its workload identity (`AuthorizationPolicy`). A NetworkPolicy also limits it.
 */
@service(#{ title: "Scrollout F2 server reports" })
@info(#{
  version: "0.1.0",
  contact: #{
    name: "Scrollout F2",
    url: "https://github.com/Scrollout/scrollout-f2-gateway",
  },
  license: #{
    name: "MIT",
    url: "https://github.com/Scrollout/scrollout-f2-gateway/blob/main/LICENSE",
  },
})
@tagMetadata(
  "reports",
  #{ description: "Which revision each server uses, and the registration" }
)
@server("http://config-write:8081", "Cluster network")
@useAuth(NoAuth)
namespace ScrolloutF2.ServerReports;

/** A later version can add values. `config-write` accepts each value of 1 to 64 letters. */
enum RefusalReason {
  unknownFormat,
  invalidContent,
  cannotStoreRevision,
  baseRefused,
}

model RefusedRevision {
  revision: RevisionNumber;
  reason: RefusalReason;
}

/** The complete state of one server at one time. It replaces the stored report. `config-write` ignores an unknown field and logs its name (`reportFieldIgnored`). */
model ServerReport {
  /** The server has the mark of its registration on its disk. `false` asks for the registration. */
  registered: boolean;

  /** Absent while the server has no settings that it can use, for example before the first revision. */
  current?: RevisionNumber;

  /** Refused by this server, also before its last start. The newest applied revision is never in this list. */
  @maxItems(10000) refused: RefusedRevision[];

  /** The `refused` revisions of the last fetched list. Empty while one of them is `current` or on the disk. */
  @maxItems(10000) removed: RevisionNumber[];
}

model ReportAnswer {
  /** Absent before the first applied revision. A server registers only if its `current` is not lower. */
  newestApplied?: RevisionNumber;

  /** A server refused the `current` of this report. Then this server does not register with it. `false` without a `current`. */
  currentRefused: boolean;
}

model ReportState {
  /** `false` after the removal of the server. */
  registered: boolean;
}

/** The report replaced the stored one. */
model Replaced {
  @statusCode _: 200;

  /** Number of this report. A strong tag. The next report names it in `If-Match`. */
  @header("ETag") eTag: string;

  @body answer: ReportAnswer;
}

/** The server is new on the server list. */
model Added {
  @statusCode _: 201;

  /** Number of this report. A strong tag. The next report names it in `If-Match`. */
  @header("ETag") eTag: string;

  @body answer: ReportAnswer;
}

/** The server is known. */
model KnownServer {
  @statusCode _: 200;

  /** Number of the stored report, or of the removal. */
  @header("ETag") eTag: string;

  @body state: ReportState;
}

/** The body is not correct JSON, a required field is absent, a field has a wrong type, or the headers are not one precondition. Nothing is stored. */
model Malformed {
  @statusCode _: 400;
  ...ProblemBody;
}

/** A newer report or a removal is stored (`report-outdated`). Nothing is stored. */
model PreconditionFailed {
  @statusCode _: 412;
  ...ProblemBody;
}

/** The body has more than 1 MiB. Nothing is stored. */
model TooLarge {
  @statusCode _: 413;
  ...ProblemBody;
}

/** The body is not `application/json`. Nothing is stored. */
model UnsupportedMediaType {
  @statusCode _: 415;
  ...ProblemBody;
}

/** The name or a reason breaks a rule, a revision is not published, or `registered` is `true` for a server that is not registered (`invalid-report`). Nothing is stored. */
model InvalidReport {
  @statusCode _: 422;
  ...ProblemBody;
}

/** The report does not say which stored report it replaces, or that it is the first one. Nothing is stored. */
model PreconditionRequired {
  @statusCode _: 428;
  ...ProblemBody;
}

@route("/serverReports")
@tag("reports")
interface Reports {
  /** The number of the stored report. A server asks for it after its start, after a `412`, and after a lost answer. */
  @operationId("getServerReport") @get getServerReport(
    /** Name of the server. */
    @path server: ServerName,
  ): KnownServer | NotFound | OtherError;

  /**
   * Store the current state of a server.
   *
   * - Known server, also a removed one: send `If-Match` with the `ETag` of the last answer.
   * - Name that was never known: send `If-None-Match: *`.
   * - Neither: `428`. Both, or a list of tags, or `If-Match: *`: `400`.
   */
  @operationId("putServerReport") @put putServerReport(
    /** Name of the server. */
    @path server: ServerName,

    /** Number of the report that this one replaces. */
    @header ifMatch?: string,

    /** Only for a name that was never known. */
    @header ifNoneMatch?: "*",

    @body report: ServerReport,
  ):
    | Replaced
    | Added
    | Malformed
    | PreconditionFailed
    | TooLarge
    | UnsupportedMediaType
    | InvalidReport
    | PreconditionRequired
    | OtherError;
}
