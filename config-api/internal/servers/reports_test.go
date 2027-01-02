package servers_test

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/servers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
)

//go:embed testdata/hold_lock.sql
var holdLock string

const (
	firstReport = `{"registered":false,"current":200,"refused":[],"removed":[]}`
	nextReport  = `{"registered":true,"current":200,"refused":[{"revision":300,"reason":"invalidContent"}],"removed":[300]}`
)

// nextReportOf is the report of a registered server that uses this revision and refused none.
func nextReportOf(current int) string {
	return `{"registered":true,"current":` + strconv.Itoa(current) + `,"refused":[],"removed":[]}`
}

// isServerName has the rule of the contract.
func isServerName(text string) bool {
	return len(text) <= 253 && regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`).MatchString(text)
}

// report asks for the number of the stored report and sends the next one, as a server does after its start.
func (s *system) report(t *testing.T, server, body string) answer {
	t.Helper()
	sent := put(server, body, "If-None-Match", "*")
	if known := s.send(t, get(server)); known.status == http.StatusOK {
		sent = put(server, body, "If-Match", known.tag)
	}
	got := s.send(t, sent)
	if got.status != http.StatusOK && got.status != http.StatusCreated {
		t.Errorf("the report of %s: %d %v", server, got.status, got.body)
	}
	return got
}

// wantState compares the answer to the question of mail-1 for its number.
func (s *system) wantState(t *testing.T, isRegistered bool, tag string) {
	t.Helper()
	got := s.send(t, get("mail-1"))
	wantAnswer(t, "question", got, http.StatusOK, "")
	expect.Equal(t, "state", got.body, map[string]any{"registered": isRegistered})
	expect.Equal(t, "ETag", got.tag, tag)
}

// entries gives each log entry of an event. Each line must be one JSON object.
func (s *system) entries(t *testing.T, event string) []map[string]any {
	t.Helper()
	var found []map[string]any
	for line := range strings.Lines(s.log.String()) {
		var entry map[string]any
		expect.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry["msg"] == event {
			found = append(found, entry)
		}
	}
	return found
}

// wantRejected needs the answer, no change of a row since the step "remember the servers", and one log entry.
func (s *system) wantRejected(t *testing.T, what string, sent call, status int, problem string) {
	t.Helper()
	before := len(s.entries(t, "reportRejected"))
	got := s.send(t, sent)
	wantAnswer(t, what, got, status, problem)
	s.step(t, "no row is different")
	entries := s.entries(t, "reportRejected")[before:]
	if len(entries) != 1 {
		t.Errorf("%s: %d entries reportRejected, want 1", what, len(entries))
		return
	}
	entry := entries[0]
	expect.Equal(t, what+", level", entry["level"], any("WARN"))
	expect.Equal(t, what+", reason", entry["reason"], any(problem))
	wantServer := any(sent.server)
	if !isServerName(sent.server) {
		wantServer = nil
	}
	expect.Equal(t, what+", server", entry["server"], wantServer)
	// This is the address of the connection. A header cannot change it.
	expect.Equal(t, what+", source address", entry["sourceAddress"], any("192.0.2.1"))
	traceID, _ := entry["traceId"].(string)
	expect.Equal(t, what+", instance", got.body["instance"], any("urn:trace:"+traceID))
}

func TestAFirstReportRegistersTheServer(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	wantAnswer(t, "unknown server", s.send(t, get("mail-1")), http.StatusNotFound, "not-found")
	stored := s.send(t, put("mail-1", firstReport, "If-None-Match", "*"))
	wantAnswer(t, "first report", stored, http.StatusCreated, "")
	expect.Equal(t, "answer", stored.body, map[string]any{"newestApplied": 200.0, "currentRefused": false})
	// The clock of the database can differ a little from the one of the test.
	if age := time.Since(time.UnixMicro(stored.number(t))); age.Abs() > time.Minute {
		t.Errorf("the number %s is not the time of the report", stored.tag)
	}
	s.wantState(t, true, stored.tag)
	s.wantStored(t, map[string]string{"mail-1": firstReport})
	expect.Equal(t, "rejections", len(s.entries(t, "reportRejected")), 0)
	expect.Equal(t, "ignored fields", len(s.entries(t, "reportFieldIgnored")), 0)
}

func TestEachReportReplacesTheStoredOne(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	const other = `{"registered":false,"current":100,"refused":[],"removed":[]}`
	_ = s.report(t, "mail-2", other)
	last := s.report(t, "mail-1", firstReport)
	for _, body := range []string{
		firstReport,
		nextReport,
		nextReport,
		`{"registered":true,"refused":[],"removed":[]}`,
		`{"registered":true,"current":200,"refused":[{"revision":400,"reason":"newReason"}],"removed":[]}`,
		nextReportOf(100),
		`{"registered":true,"current":100,"refused":[{"revision":400,"reason":"b"},{"revision":300,"reason":"a"}],"removed":[400,300]}`,
	} {
		s.step(t, "remember the servers")
		sent := put("mail-1", body, "If-Match", last.tag)
		sent.header.Set("Content-Type", "application/json; charset=utf-8")
		stored := s.send(t, sent)
		wantAnswer(t, body, stored, http.StatusOK, "")
		if stored.number(t) <= last.number(t) {
			t.Errorf("%s comes after %s", stored.tag, last.tag)
		}
		s.wantState(t, true, stored.tag)
		s.step(t, "mail-1 has a new report and the old registration")
		s.wantStored(t, map[string]string{"mail-1": body, "mail-2": other})
		last = stored
	}
}

// The server lost its disk, so it asks for the registration again. It is still on the server list.
func TestARegisteredServerWithoutItsMark(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	_ = s.report(t, "mail-1", firstReport)
	marked := s.report(t, "mail-1", nextReport)
	wantAnswer(t, "first report again", s.send(t, put("mail-1", firstReport, "If-Match", marked.tag)), http.StatusOK, "")
	s.wantStored(t, map[string]string{"mail-1": firstReport})
}

func TestTheNumberGrowsWhenTheClockGoesBack(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	_ = s.report(t, "mail-1", firstReport)
	s.step(t, "the clock goes back")
	s.wantState(t, true, `"9000000000000000000"`)
	expect.Equal(t, "next number", s.report(t, "mail-1", nextReport).tag, `"9000000000000000001"`)
}

// The answer was lost, so the server sends the same report again. The result is the same as with one report.
func TestARepeatedReport(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	first := put("mail-1", firstReport, "If-None-Match", "*")
	stored := s.send(t, first)
	wantAnswer(t, "first report", stored, http.StatusCreated, "")
	s.step(t, "remember the servers")
	s.wantRejected(t, "first report again", first, http.StatusPreconditionFailed, "report-outdated")
	s.wantState(t, true, stored.tag)
	wantAnswer(t, "first report with its number", s.send(t, put("mail-1", firstReport, "If-Match", stored.tag)), http.StatusOK, "")
	s.step(t, "mail-1 has a new report and the old registration")

	next := put("mail-1", nextReport, "If-Match", s.send(t, get("mail-1")).tag)
	wantAnswer(t, "next report", s.send(t, next), http.StatusOK, "")
	s.step(t, "remember the servers")
	s.wantRejected(t, "next report again", next, http.StatusPreconditionFailed, "report-outdated")
	_ = s.report(t, "mail-1", nextReport)
	s.wantStored(t, map[string]string{"mail-1": nextReport})
}

func TestReportsAtTheSameTime(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	// race sends one report of each kind at the same moment, and gives the one that is stored.
	race := func(what string, status int, name, value, form string) string {
		t.Helper()
		const reports = 10
		sent, got := make([]string, reports), make([]answer, reports)
		var group sync.WaitGroup
		for i := range reports {
			sent[i] = fmt.Sprintf(form, strings.Repeat("a", i+1))
			group.Go(func() { got[i] = s.send(t, put("mail-1", sent[i], name, value)) })
		}
		group.Wait()
		tag, stored := s.send(t, get("mail-1")).tag, ""
		for i := range got {
			if got[i].status != status {
				wantAnswer(t, what, got[i], http.StatusPreconditionFailed, "report-outdated")
				continue
			}
			expect.Equal(t, what+", a second stored report", stored, "")
			expect.Equal(t, what+", ETag", got[i].tag, tag)
			stored = sent[i]
		}
		if stored == "" {
			t.Fatalf("%s: none is stored", what)
		}
		s.wantStored(t, map[string]string{"mail-1": stored})
		return tag
	}
	const form = `"current":200,"refused":[{"revision":400,"reason":"%s"}],"removed":[]}`
	tag := race("first reports", http.StatusCreated, "If-None-Match", "*", `{"registered":false,`+form)
	tag = race("next reports", http.StatusOK, "If-Match", tag, `{"registered":true,`+form)
	_ = race("reports without the mark", http.StatusOK, "If-Match", tag, `{"registered":false,`+form)
}

// A report from before the removal must not register the server again.
func TestALateReportAfterTheRemoval(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	before := s.report(t, "mail-1", firstReport)
	s.step(t, "remove mail-1")
	s.step(t, "remember the servers")
	removal := s.send(t, get("mail-1")).tag
	if removal == before.tag {
		t.Errorf("the removal has the number %s of the last report", removal)
	}
	for what, sent := range map[string]call{
		"next report":              put("mail-1", nextReport, "If-Match", before.tag),
		"report without the mark":  put("mail-1", firstReport, "If-Match", before.tag),
		"first report":             put("mail-1", firstReport, "If-None-Match", "*"),
		"first report with a mark": put("mail-1", nextReport, "If-None-Match", "*"),
	} {
		s.wantRejected(t, what, sent, http.StatusPreconditionFailed, "report-outdated")
		s.wantState(t, false, removal)
	}
}

func TestARemovedServerRegistersAgain(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	_ = s.report(t, "mail-1", firstReport)
	_ = s.report(t, "mail-1", nextReport)
	s.step(t, "remove mail-1")
	s.step(t, "remember the servers")
	removal := s.send(t, get("mail-1"))
	s.wantRejected(t, "report with a mark", put("mail-1", nextReport, "If-Match", removal.tag), http.StatusUnprocessableEntity, "invalid-report")
	s.wantState(t, false, removal.tag)
	again := s.send(t, put("mail-1", firstReport, "If-Match", removal.tag))
	// A removed server is not on the server list, so this report adds it.
	wantAnswer(t, "new first report", again, http.StatusCreated, "")
	if again.number(t) <= removal.number(t) {
		t.Errorf("%s comes after %s", again.tag, removal.tag)
	}
	s.wantState(t, true, again.tag)
	s.step(t, "mail-1 has a new registration")
	s.wantStored(t, map[string]string{"mail-1": firstReport})
}

// The number comes before the rules for the content: after 422, a server would only repeat its report.
func TestTheNumberOfTheReplacedReport(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	old := s.report(t, "mail-1", firstReport).tag
	tag := s.report(t, "mail-1", nextReport).tag
	const unknown = `{"registered":true,"current":500,"refused":[],"removed":[]}`
	s.step(t, "remember the servers")
	for what, sent := range map[string]call{
		"old number":                                put("mail-1", nextReport, "If-Match", old),
		"old number, unknown revision":              put("mail-1", unknown, "If-Match", old),
		"first report of a known server":            put("mail-1", firstReport, "If-None-Match", "*"),
		"known server with a mark":                  put("mail-1", nextReport, "If-None-Match", "*"),
		"known server, unknown revision":            put("mail-1", unknown, "If-None-Match", "*"),
		"number of an unknown server":               put("mail-2", firstReport, "If-Match", tag),
		"number of an unknown server with a mark":   put("mail-2", nextReport, "If-Match", tag),
		"number of an unknown server, and revision": put("mail-2", unknown, "If-Match", tag),
		"weak tag":             put("mail-1", nextReport, "If-Match", "W/"+tag),
		"tag of another kind":  put("mail-1", nextReport, "If-Match", `"abc"`),
		"number with a zero":   put("mail-1", nextReport, "If-Match", `"0`+strings.TrimPrefix(tag, `"`)),
		"number over 64 bits":  put("mail-1", nextReport, "If-Match", `"9223372036854775808"`),
		"number below nothing": put("mail-1", nextReport, "If-Match", `"-1"`),
	} {
		s.wantRejected(t, what, sent, http.StatusPreconditionFailed, "report-outdated")
	}
	wantAnswer(t, "stored number", s.send(t, put("mail-1", nextReport, "If-Match", tag)), http.StatusOK, "")
}

func TestAReportNeedsOnePrecondition(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	tag := s.report(t, "mail-1", firstReport).tag
	both := put("mail-1", nextReport, "If-Match", tag)
	both.header.Set("If-None-Match", "*")
	two := put("mail-1", nextReport, "If-Match", tag)
	two.header.Add("If-Match", tag)
	s.step(t, "remember the servers")
	s.wantRejected(t, "none", put("mail-1", nextReport, "X", ""), http.StatusPreconditionRequired, "precondition-required")
	s.wantRejected(t, "none, unknown server", put("mail-2", firstReport, "X", ""), http.StatusPreconditionRequired, "precondition-required")
	for what, sent := range map[string]call{
		"both":                     both,
		"two lines":                two,
		"list of tags":             put("mail-1", nextReport, "If-Match", tag+`, "1"`),
		"any tag":                  put("mail-1", nextReport, "If-Match", "*"),
		"tag without quotes":       put("mail-1", nextReport, "If-Match", strings.Trim(tag, `"`)),
		"If-None-Match with a tag": put("mail-1", nextReport, "If-None-Match", tag),
	} {
		s.wantRejected(t, what, sent, http.StatusBadRequest, "malformed")
	}
}

func TestABodyOfAnotherForm(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.step(t, "remember the servers")
	for what, body := range map[string]string{
		"empty":                   ``,
		"no JSON":                 `{`,
		"a list":                  `[]`,
		"null":                    `null`,
		"two objects":             firstReport + firstReport,
		"registered, text":        `{"registered":"false","refused":[],"removed":[]}`,
		"registered, null":        `{"registered":null,"refused":[],"removed":[]}`,
		"current, text":           `{"registered":false,"current":"200","refused":[],"removed":[]}`,
		"current, null":           `{"registered":false,"current":null,"refused":[],"removed":[]}`,
		"current, part":           `{"registered":false,"current":200.5,"refused":[],"removed":[]}`,
		"refused, null":           `{"registered":false,"refused":null,"removed":[]}`,
		"refused, object":         `{"registered":false,"refused":{},"removed":[]}`,
		"refused, number":         `{"registered":false,"refused":[300],"removed":[]}`,
		"refused, null in it":     `{"registered":false,"refused":[null],"removed":[]}`,
		"refused, revision, text": `{"registered":false,"refused":[{"revision":"300","reason":"a"}],"removed":[]}`,
		"refused, reason, number": `{"registered":false,"refused":[{"revision":300,"reason":7}],"removed":[]}`,
		"removed, null":           `{"registered":false,"refused":[],"removed":null}`,
		"removed, text in it":     `{"registered":false,"refused":[],"removed":["300"]}`,
		"removed, null in it":     `{"registered":false,"refused":[],"removed":[null]}`,
	} {
		s.wantRejected(t, what, put("mail-1", body, "If-None-Match", "*"), http.StatusBadRequest, "malformed")
	}
	for _, mediaType := range []string{"", "text/plain", "application/problem+json", "application/"} {
		sent := put("mail-1", firstReport, "If-None-Match", "*")
		sent.header.Set("Content-Type", mediaType)
		s.wantRejected(t, "type "+mediaType, sent, http.StatusUnsupportedMediaType, "unsupported-media-type")
	}
}

// The contract needs these fields. An absent one is a wrong form, not a wrong value.
func TestAReportWithoutAFieldIsRejected(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.step(t, "remember the servers")
	for what, body := range map[string]string{
		"registered":        `{"refused":[],"removed":[]}`,
		"refused":           `{"registered":false,"removed":[]}`,
		"removed":           `{"registered":false,"refused":[]}`,
		"refused, revision": `{"registered":false,"refused":[{"reason":"a"}],"removed":[]}`,
		"refused, reason":   `{"registered":false,"refused":[{"revision":300}],"removed":[]}`,
		// Go also reads a name with other upper and lower case letters, but the contract does not have it.
		"registered, other case":      `{"Registered":false,"refused":[],"removed":[]}`,
		"refused, reason, other case": `{"registered":false,"refused":[{"revision":300,"Reason":"a"}],"removed":[]}`,
	} {
		s.wantRejected(t, "without "+what, put("mail-1", body, "If-None-Match", "*"), http.StatusBadRequest, "malformed")
	}
}

func TestAWrongValueInAReport(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.step(t, "remember the servers")
	refused := func(revision, reason string) string {
		return `{"registered":false,"refused":[{"revision":400,"reason":"a"},{"revision":` + revision + `,"reason":` + reason + `}],"removed":[]}`
	}
	for what, body := range map[string]string{
		"a mark without a registration":   nextReport,
		"current, not published":          `{"registered":false,"current":500,"refused":[],"removed":[]}`,
		"current, unknown":                `{"registered":false,"current":600,"refused":[],"removed":[]}`,
		"current, zero":                   `{"registered":false,"current":0,"refused":[],"removed":[]}`,
		"current, below zero":             `{"registered":false,"current":-200,"refused":[],"removed":[]}`,
		"refused, not published":          refused("500", `"a"`),
		"refused, zero":                   refused("0", `"a"`),
		"removed, not published":          `{"registered":false,"refused":[],"removed":[300,500]}`,
		"removed, zero":                   `{"registered":false,"refused":[],"removed":[300,0]}`,
		"reason, empty":                   refused("300", `""`),
		"reason, a digit":                 refused("300", `"reason1"`),
		"reason, a space":                 refused("300", `"a b"`),
		"reason, a line break at its end": refused("300", `"a\n"`),
		"reason, HTML":                    refused("300", `"<b>"`),
	} {
		s.wantRejected(t, what, put("mail-1", body, "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report")
	}
	for _, name := range []string{"Mail-1", "-mail", "mail-", "mail..example", "mail.example.", "mail_1", "mail 1", "mail-1\n", "a/b", "m\u00e4il", "<b>"} {
		s.wantRejected(t, fmt.Sprintf("name %q", name), put(name, firstReport, "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report")
		wantAnswer(t, fmt.Sprintf("question of %q", name), s.send(t, get(name)), http.StatusNotFound, "not-found")
	}
}

// Each pair has the largest permitted value, and the next one.
func TestTheLimitsOfAReport(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.step(t, "publish 10001 revisions")
	const maxBody = 1 << 20
	withReason := func(length int) string {
		return `{"registered":false,"refused":[{"revision":300,"reason":"` + strings.Repeat("a", length) + `"}],"removed":[]}`
	}
	// list has the revisions from 1001 on.
	list := func(length int, form string) string {
		entries := make([]string, length)
		for i := range entries {
			entries[i] = fmt.Sprintf(form, 1001+i)
		}
		return "[" + strings.Join(entries, ",") + "]"
	}
	refused := func(length int) string {
		return `{"registered":false,"refused":` + list(length, `{"revision":%d,"reason":"a"}`) + `,"removed":[]}`
	}
	removed := func(length int) string {
		return `{"registered":false,"refused":[],"removed":` + list(length, `%d`) + `}`
	}
	longest := strings.Repeat("a", 253)
	for what, limit := range map[string]struct {
		server, good string
		wrong        call
		status       int
		problem      string
	}{
		"name":    {longest, firstReport, put(longest+"a", firstReport, "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report"},
		"reason":  {"reason", withReason(64), put("wrong", withReason(65), "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report"},
		"refused": {"refused", refused(10000), put("wrong", refused(10001), "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report"},
		"removed": {"removed", removed(10000), put("wrong", removed(10001), "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report"},
		"body": {
			"body", firstReport + strings.Repeat(" ", maxBody-len(firstReport)),
			put("wrong", firstReport+strings.Repeat(" ", maxBody+1-len(firstReport)), "If-None-Match", "*"), http.StatusRequestEntityTooLarge, "too-large",
		},
	} {
		wantAnswer(t, what+", largest", s.send(t, put(limit.server, limit.good, "If-None-Match", "*")), http.StatusCreated, "")
		s.step(t, "remember the servers")
		s.wantRejected(t, what+", too large", limit.wrong, limit.status, limit.problem)
	}
}

// A server registers only if its revision is not older than newestApplied, and no server refused it.
func TestTheAnswerToAReport(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	want := func(what, server, body string, isRefused bool) {
		t.Helper()
		expect.Equal(t, what, s.report(t, server, body).body, map[string]any{"newestApplied": 200.0, "currentRefused": isRefused})
	}
	const refuses = `{"registered":true,"current":200,"refused":[{"revision":400,"reason":"a"}],"removed":[]}`
	_ = s.report(t, "mail-1", firstReport)
	_ = s.report(t, "mail-2", firstReport)
	want("no revision in use", "mail-2", `{"registered":true,"refused":[],"removed":[]}`, false)
	want("nobody refused it", "mail-2", nextReportOf(400), false)
	want("a stored refusal", "mail-2", nextReportOf(300), true)
	want("a stored refusal, new server", "mail-3", `{"registered":false,"current":300,"refused":[],"removed":[]}`, true)

	want("the own refusal of another revision", "mail-1", refuses, false)
	want("another server refuses it", "mail-2", nextReportOf(400), true)
	want("another server refuses it, new server", "mail-4", `{"registered":false,"current":400,"refused":[],"removed":[]}`, true)
	want("another server refuses another revision", "mail-2", nextReportOf(200), false)
	want("no revision in use after a refusal", "mail-2", `{"registered":true,"refused":[],"removed":[]}`, false)
	want("the last report has no refusal", "mail-1", nextReport, false)
	want("nobody refuses it any more", "mail-2", nextReportOf(400), false)
	want("the own refusal", "mail-1", strings.Replace(refuses, "200", "400", 1), true)
	s.step(t, "remove mail-1")
	want("only a removed server refuses it", "mail-2", nextReportOf(400), false)

	s.step(t, "no revision has a result")
	got := s.report(t, "mail-2", nextReportOf(400))
	expect.Equal(t, "no applied revision", got.body, map[string]any{"currentRefused": false})
}

func TestAnUnknownFieldIsIgnored(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	const traceID = "0af7651916cd43dd8448eb211c80319c"
	const known = `"registered":false,"refused":[],"removed":[]`
	long := strings.Repeat("\u00e4", 70)
	lines := 0
	for server, test := range map[string]struct{ body, field string }{
		"one":        {`{"x":1,` + known + `}`, "x"},
		"first":      {`{"zeta":{"alpha":1},` + known + `,"beta":2}`, "zeta"},
		"other-case": {`{` + known + `,"Current":200}`, "Current"},
		"line-break": {`{` + known + `,"a\n{\"level\":\"ERROR\"}":1}`, "a\n{\"level\":\"ERROR\"}"},
		"long":       {`{` + known + `,"` + long + `":1}`, long},
	} {
		sent := put(server, test.body, "If-None-Match", "*")
		sent.header.Set("Traceparent", "00-"+traceID+"-b7ad6b7169203331-01")
		wantAnswer(t, server, s.send(t, sent), http.StatusCreated, "")
		entries := s.entries(t, "reportFieldIgnored")
		lines++
		if len(entries) != lines {
			t.Fatalf("%s: %d entries reportFieldIgnored, want %d", server, len(entries), lines)
		}
		entry := entries[lines-1]
		expect.Equal(t, server+", level", entry["level"], any("WARN"))
		expect.Equal(t, server+", server", entry["server"], any(server))
		expect.Equal(t, server+", trace", entry["traceId"], any(traceID))
		// The log has at most 64 characters of a name, and cuts it only after a complete one.
		field, _ := entry["field"].(string)
		size := utf8.RuneCountInString(field)
		if test.field == long && (size < 1 || size > 64 || !strings.HasPrefix(long, field)) || test.field != long && field != test.field {
			t.Errorf("%s: field = %q with %d characters", server, field, size)
		}
	}
	stored := `{` + known + `}`
	s.wantStored(t, map[string]string{"one": stored, "first": stored, "other-case": stored, "line-break": stored, "long": stored})

	s.step(t, "remember the servers")
	s.wantRejected(t, "wrong report", put("wrong", `{"x":1,"current":500,`+known+`}`, "If-None-Match", "*"), http.StatusUnprocessableEntity, "invalid-report")
	expect.Equal(t, "entries after a rejected report", len(s.entries(t, "reportFieldIgnored")), lines)
}

func TestAnUnknownFieldOfARefusalIsNotStored(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	body := strings.Replace(nextReport, `"reason"`, `"x":1,"reason"`, 1)
	_ = s.report(t, "mail-1", firstReport)
	_ = s.report(t, "mail-1", body)
	s.wantStored(t, map[string]string{"mail-1": nextReport})
	entries := s.entries(t, "reportFieldIgnored")
	if len(entries) != 1 || entries[0]["field"] != "x" {
		t.Errorf("entries reportFieldIgnored: %v", entries)
	}
}

// config-worker holds the lock from its read of the servers to the stored result. A registration in between would make "applied" false.
// The registration waits, and its answer has the new result.
func TestARegistrationWaitsForTheResults(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	_ = s.report(t, "mail-2", firstReport)
	held := make(chan error, 1)
	go func() { held <- s.database.Run(t.Context(), databasetest.Worker, holdLock) }()
	s.step(t, "wait until the lock is held")
	_ = s.report(t, "mail-2", nextReport)
	s.step(t, "the lock is still held")
	got := s.send(t, put("mail-1", firstReport, "If-None-Match", "*"))
	wantAnswer(t, "first report", got, http.StatusCreated, "")
	expect.Equal(t, "newest applied revision", got.body["newestApplied"], any(400.0))
	expect.NoError(t, <-held)
}

// The last step of a report is a read. Its fault takes the stored row back.
func TestAFaultStoresNothing(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	tag := s.report(t, "mail-1", firstReport).tag
	s.step(t, "config-write cannot read the results")
	s.step(t, "remember the servers")
	for what, sent := range map[string]call{
		"first report": put("mail-2", firstReport, "If-None-Match", "*"), "next report": put("mail-1", nextReport, "If-Match", tag),
	} {
		s.wantRejected(t, what, sent, http.StatusInternalServerError, "internal")
		if detail, isThere := s.send(t, sent).body["detail"]; isThere {
			t.Errorf("%s: the answer names the cause: %v", what, detail)
		}
	}
}

func TestStoreIsAway(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	expect.NoError(t, s.database.Drop(t.Context()))
	wantAnswer(t, "question", s.send(t, get("mail-1")), http.StatusServiceUnavailable, "unavailable")
	wantAnswer(t, "report", s.send(t, put("mail-1", firstReport, "If-None-Match", "*")), http.StatusServiceUnavailable, "unavailable")
	entries := s.entries(t, "reportRejected")
	if len(entries) != 1 || entries[0]["reason"] != "unavailable" {
		t.Errorf("entries reportRejected: %v", entries)
	}
}

func TestWrongParametersAreRefused(t *testing.T) {
	t.Parallel()
	// The database opens no connection before its first question.
	opened := expect.Must(database.Open(t.Context(), "postgres://127.0.0.1:1/settings"))
	defer opened.Close()
	store := expect.Must(servers.NewStore(opened))
	logger := slog.New(slog.DiscardHandler)
	written := expect.Must(answers.New(logger))
	newAPI := func(logger *slog.Logger, written *answers.Answers, store *servers.Store) func() error {
		return func() error { _, err := servers.NewAPI(logger, written, store); return err }
	}
	expect.RefuseAll(t, []expect.WrongCall{
		{Function: "NewStore", Parameter: "opened", Call: func() error { _, err := servers.NewStore(nil); return err }},
		{Function: "NewAPI", Parameter: "logger", Call: newAPI(nil, written, store)},
		{Function: "NewAPI", Parameter: "written", Call: newAPI(logger, nil, store)},
		{Function: "NewAPI", Parameter: "store", Call: newAPI(logger, written, nil)},
		{Function: "State", Parameter: "server", Call: func() error { _, err := store.State(t.Context(), settings.ServerName{}); return err }},
		{Function: "Put", Parameter: "Server", Call: func() error { _, err := store.Put(t.Context(), servers.PutRequest{}); return err }},
		{Function: "Put", Parameter: "Replaced", Call: func() error { _, err := store.Put(t.Context(), servers.PutRequest{Replaced: -1}); return err }},
	})
}
