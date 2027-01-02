# Problems

Each error of an HTTP API of Scrollout F2 has the format of [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457). Its field `type` is the address of one section of this page.

The field `instance` has the ID of the log entry: `urn:trace:` for a service, `urn:uuid:` for the proxy.

A type keeps its address, also if this page moves. Compare the address as text. Do not load it.

## unauthenticated

**Status:** `401`

The request has no access token, or the token is not valid.

**Solution:** Log in again, and send a valid access token.

## role-missing

**Status:** `403`

The token is valid, but its account does not have the role Administrator.

**Solution:** Ask an administrator of the identity provider for this role.

## not-found

**Status:** `404`

The host or the resource does not exist. For the settings of a message, this server does not have the revision.

**Solution:** Check the address.

## malformed

**Status:** `400`. The proxy can also send another status from `400` to `499`, or `501`.

Nobody can read the request, e.g. because the JSON or a header is wrong.

**Solution:** Correct the request. The field `detail`, if there is one, names the fault.

## invalid-values

**Status:** `422`

One or more values are not permitted. Nothing is stored.

**Solution:** Correct each value in the field `errors`.

## precondition-required

**Status:** `428`

The request does not state if it adds or changes a domain. For the report of a mail server, it does not state which report it replaces.

**Solution:** To add a domain, send `If-None-Match: *`. To change one, send `If-Match` with its `ETag`. The same rule applies to the first and to each next report.

## domain-changed

**Status:** `412`

Another person changed this domain after you loaded it. Nothing is stored.

**Solution:** Load the domain again, and repeat your change.

## domain-exists

**Status:** `412`

The domain to add exists. Nothing is stored.

**Solution:** Load the domain, and change it.

## domains-not-in-revision

**Status:** `409`

The question for the settings of a message has no recipient, more than one domain, or a domain that is not in the revision.

**Solution:** Send only recipients of one domain of this revision.

## report-outdated

**Status:** `412`

A newer report of this mail server, or its removal, is stored. Nothing of this report is stored.

**Solution:** Ask for the number of the stored report, and send the current state with it in `If-Match`.

## invalid-report

**Status:** `422`

The report of a mail server breaks a rule:

- The name of the server, a reason, or the length of a list is not permitted.
- A revision is not published.
- `registered` is `true`, but the server is not registered.

Nothing is stored.

**Solution:** Correct the report. The field `detail` names the fault.

## too-large

**Status:** `413` for the content, `431` for the headers

The request is larger than the limit.

**Solution:** Send a smaller request.

## unsupported-media-type

**Status:** `415`

The content is not JSON.

**Solution:** Send the content with `Content-Type: application/json`.

## method-not-allowed

**Status:** `405`

This resource does not have this method.

**Solution:** Use a method in the header `Allow`.

## unavailable

**Status:** `503`. The proxy can also send another status from `500` to `599`.

A part of the system does not answer at this time.

**Solution:** Try again later.

## internal

**Status:** `500`

The request failed because of a fault in the service.

**Solution:** Look for the ID of `instance` in the log.
