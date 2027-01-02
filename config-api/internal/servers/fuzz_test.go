package servers_test

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// No database runs here, so only a report that passes each check of its own content gets 503.
// Each other one gets a clear refusal, and no input makes a log entry of its own.
func FuzzPutServerReport(f *testing.F) {
	opened := expect.Must(database.Open(f.Context(), "postgres://127.0.0.1:1/settings"))
	f.Cleanup(opened.Close)
	const jsonType, tag = "application/json", `"7"`
	f.Add("mail-1", "", "*", jsonType, firstReport)
	f.Add("mail-1.a.example", tag, "", jsonType+"; charset=utf-8", nextReport)
	f.Add("Mail-1", tag, "", jsonType, nextReport)
	f.Add("mail-1", tag, "*", jsonType, nextReport)
	f.Add("mail-1", `W/"7"`, "", jsonType, nextReport)
	f.Add("mail-1", "", "", jsonType, nextReport)
	f.Add("mail-1", tag, "", "text/plain", nextReport)
	f.Add("mail-1", tag, "", jsonType, `{"registered":true,"refused":[{"revision":3,"reason":"a b"}],"removed":[]}`)
	f.Add("mail-1", tag, "", jsonType, `{"registered":true,"refused":[null],"removed":null}`)
	f.Add("mail-1", tag, "", jsonType, `{"Registered":true,"refused":[],"removed":[],"a\n{}":1}`)
	f.Fuzz(func(t *testing.T, server, match, noneMatch, mediaType, body string) {
		// The router sends such a path to another address, so it never reaches the operation.
		if name := "/" + server; name == "/" || path.Clean(name) != name {
			t.Skip()
		}
		log := &bytes.Buffer{}
		sent := call{http.MethodPut, server, body, http.Header{"Content-Type": {mediaType}}}
		if match != "" {
			sent.header.Set("If-Match", match)
		}
		if noneMatch != "" {
			sent.header.Set("If-None-Match", noneMatch)
		}
		recorder := httptest.NewRecorder()
		newHandler(t, log, opened).ServeHTTP(recorder, sent.request(t.Context()))
		permitted := []int{
			http.StatusBadRequest, http.StatusPreconditionFailed, http.StatusRequestEntityTooLarge,
			http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity, http.StatusPreconditionRequired,
		}
		if isServerName(server) && isPrecondition(match, noneMatch) && isJSON(mediaType) && isReport([]byte(body)) {
			permitted = append(permitted, http.StatusServiceUnavailable)
		}
		if !slices.Contains(permitted, recorder.Code) {
			t.Errorf("%q %q %q %q %q gives %d", server, match, noneMatch, mediaType, body, recorder.Code)
		}
		wantServerInLog(t, log.String(), server)
	})
}

// wantServerInLog needs one JSON object in each line, and no entry that names another server or a text that is no name.
func wantServerInLog(t *testing.T, log, server string) {
	t.Helper()
	for line := range strings.Lines(log) {
		var entry map[string]any
		expect.NoError(t, json.Unmarshal([]byte(line), &entry))
		if name, isThere := entry["server"]; isThere && (name != any(server) || !isServerName(server)) {
			t.Errorf("the server %q is in the entry %s", server, line)
		}
	}
}

// isPrecondition says that the headers are one precondition. A tag that config-write never gave is no reason for another answer than 412,
// so the database can also see it.
func isPrecondition(match, noneMatch string) bool {
	if match == "" {
		return noneMatch == "*"
	}
	return noneMatch == "" && regexp.MustCompile(`^(W/)?"[\x21\x23-\x7e]*"$`).MatchString(match)
}

func isJSON(text string) bool {
	mediaType, _, err := mime.ParseMediaType(text)
	return err == nil && mediaType == "application/json"
}

// isReport has the rules of the contract for a report, without the database.
func isReport(body []byte) bool {
	var report map[string]json.RawMessage
	if json.Unmarshal(body, &report) != nil || !slices.Contains([]string{"true", "false"}, string(report["registered"])) {
		return false
	}
	current, isThere := report["current"]
	return (!isThere || isRevision(current)) && isListOf(report["removed"], isRevision) && isListOf(report["refused"], func(text json.RawMessage) bool {
		var refusal map[string]json.RawMessage
		return json.Unmarshal(text, &refusal) == nil && isRevision(refusal["revision"]) && isReason(refusal["reason"])
	})
}

func isListOf(text json.RawMessage, isGood func(json.RawMessage) bool) bool {
	var list []json.RawMessage
	return json.Unmarshal(text, &list) == nil && list != nil && !slices.ContainsFunc(list, func(entry json.RawMessage) bool { return !isGood(entry) })
}

func isRevision(text json.RawMessage) bool {
	number, err := strconv.ParseInt(string(text), 10, 64)
	return err == nil && number > 0
}

func isReason(text json.RawMessage) bool {
	var reason string
	return json.Unmarshal(text, &reason) == nil && regexp.MustCompile(`^[A-Za-z]{1,64}$`).MatchString(reason)
}
