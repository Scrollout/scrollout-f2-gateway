package servers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
)

// rejection is an answer to a wrong report.
type rejection struct {
	kind   answers.Kind
	detail string
}

func malformed(detail string) *rejection { return &rejection{answers.KindMalformed, detail} }

func invalid(detail string) *rejection { return &rejection{answers.KindInvalidReport, detail} }

// readRequest makes each check that needs no database. It gives the name of the server also with a rejection, if the name is valid,
// and the names of all unknown fields.
func readRequest(w http.ResponseWriter, r *http.Request) (request PutRequest, unknown []string, wrong *rejection) {
	server, err := settings.ParseServerName(r.PathValue("server"))
	if err != nil {
		return request, nil, invalid("The name of the server is not a DNS name in lower case.")
	}
	request.Server = server
	if request.Replaced, wrong = readPrecondition(r.Header); wrong != nil {
		return request, nil, wrong
	}
	content, wrong := readBody(w, r)
	if wrong != nil {
		return request, nil, wrong
	}
	request.Report, unknown, wrong = readReport(content)
	return request, unknown, wrong
}

// readPrecondition gives 0 for a name that was never known, or the number of the report that this one replaces.
func readPrecondition(header http.Header) (settings.ReportNumber, *rejection) {
	match, noneMatch := header.Values("If-Match"), header.Values("If-None-Match")
	switch {
	case len(match) == 0 && len(noneMatch) == 0:
		return 0, &rejection{answers.KindPreconditionRequired, "Send If-None-Match: * with the first report, or If-Match with the ETag of the last answer."}
	case len(match)+len(noneMatch) > 1:
		return 0, malformed("Send only one of If-Match and If-None-Match.")
	case len(noneMatch) == 1 && noneMatch[0] == "*":
		return 0, nil
	case len(noneMatch) == 1:
		return 0, malformed("The only value for If-None-Match is *.")
	}
	// One strong or weak entity tag (RFC 9110, section 8.8.3). A list or `*` does not match.
	entityTag := regexp.MustCompile(`^(W/)?"([\x21\x23-\x7e]*)"$`)
	parts := entityTag.FindStringSubmatch(match[0])
	if parts == nil {
		return 0, malformed("Send one ETag in If-Match, with its quotation marks.")
	}
	number, err := settings.ParseReportNumber(parts[2])
	if err != nil || parts[1] != "" {
		// A tag that this API never gave: the precondition is false, not wrong.
		return 0, &rejection{answers.KindReportOutdated, "No report has this ETag."}
	}
	return number, nil
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *rejection) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, &rejection{kind: answers.KindUnsupportedMediaType}
	}
	const maxBody = 1 << 20
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return nil, &rejection{kind: answers.KindTooLarge}
		}
		return nil, malformed("The body is not complete.")
	}
	return content, nil
}

// readReport gives also the names of the unknown fields: first the ones of the report, then the ones of its refusals.
func readReport(content []byte) (report Report, unknown []string, wrong *rejection) {
	fields, unknown, isObject := readObject(content, "registered", "current", "refused", "removed")
	if !isObject {
		return Report{}, nil, malformed("The body is not a JSON object.")
	}
	hasMark, isValid := readValue[bool](fields["registered"])
	if !isValid {
		return Report{}, nil, malformed("The field registered is not true or false.")
	}
	report.HasMark = hasMark
	if current, isThere := fields["current"]; isThere {
		if report.Current, wrong = readRevision(current); wrong != nil {
			return Report{}, nil, wrong
		}
	}
	report.Refused, wrong = readList(fields["refused"], func(entry json.RawMessage) (Refusal, *rejection) {
		refusal, others, fault := readRefusal(entry)
		unknown = append(unknown, others...)
		return refusal, fault
	})
	if wrong != nil {
		return Report{}, nil, wrong
	}
	if report.Removed, wrong = readList(fields["removed"], readRevision); wrong != nil {
		return Report{}, nil, wrong
	}
	return report, unknown, nil
}

func readRefusal(entry json.RawMessage) (refusal Refusal, unknown []string, wrong *rejection) {
	fields, unknown, isObject := readObject(entry, "revision", "reason")
	if !isObject {
		return Refusal{}, nil, malformed("An entry of refused is not a JSON object.")
	}
	text, isValid := readValue[string](fields["reason"])
	if !isValid {
		return Refusal{}, nil, malformed("A reason is not a text.")
	}
	revision, wrong := readRevision(fields["revision"])
	if wrong != nil {
		return Refusal{}, nil, wrong
	}
	reason, err := settings.ParseRefusalReason(text)
	if err != nil {
		return Refusal{}, nil, invalid("A reason has 1 to 64 letters, and no other characters.")
	}
	return Refusal{revision, reason}, unknown, nil
}

func readRevision(field json.RawMessage) (settings.RevisionNumber, *rejection) {
	number, isValid := readValue[int64](field)
	if !isValid {
		return 0, malformed("A revision is not a whole number with 64 bits.")
	}
	if number < 1 {
		return 0, invalid("The number of a revision is above 0.")
	}
	return settings.RevisionNumber(number), nil
}

// readList checks each entry of a list.
func readList[T any](field json.RawMessage, read func(json.RawMessage) (T, *rejection)) ([]T, *rejection) {
	entries, isValid := readValue[[]json.RawMessage](field)
	if !isValid {
		return nil, malformed("One of the fields refused and removed is not a list.")
	}
	const maxEntries = 10000
	if len(entries) > maxEntries {
		return nil, invalid("A list has more than 10000 entries.")
	}
	list := make([]T, len(entries))
	for i, entry := range entries {
		value, wrong := read(entry)
		if wrong != nil {
			return nil, wrong
		}
		list[i] = value
	}
	return list, nil
}

// readValue refuses an absent field, null and another type.
func readValue[T any](field json.RawMessage) (value T, isValid bool) {
	var found *T
	if field == nil || json.Unmarshal(field, &found) != nil || found == nil {
		return value, false
	}
	return *found, true
}

// readObject gives the fields of one JSON object, and the names of the unknown ones in their order.
// A struct would also take a name with other upper and lower case letters, which the contract does not have.
func readObject(content []byte, known ...string) (fields map[string]json.RawMessage, unknown []string, isObject bool) {
	if json.Unmarshal(content, &fields) != nil || fields == nil {
		return nil, nil, false
	}
	// A map has no order, so the names come from a second read.
	decoder := json.NewDecoder(bytes.NewReader(content))
	if _, err := decoder.Token(); err != nil {
		return nil, nil, false
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, nil, false
		}
		if name, isText := token.(string); isText && !slices.Contains(known, name) {
			unknown = append(unknown, name)
		}
	}
	return fields, unknown, true
}
