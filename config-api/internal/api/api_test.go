package api_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/actor"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

func TestOneDomainFromAddToApplied(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	stored := s.as(t, put("/domains/A.Example", goodBody, "If-None-Match", "*"))
	wantAnswer(t, "add", stored, http.StatusAccepted, "")
	expect.Equal(t, "domain", stored.body["domain"], any("a.example"))
	expect.Equal(t, "next hop", fmt.Sprint(stored.body["newValues"]), "map[nextHop:mail.a.example spamLevel:5]")

	location := stored.header.Get("Location")
	expect.Equal(t, "result", s.as(t, get(location)).body["result"], any("waiting"))
	_, err := s.worker.Publish(t.Context())
	expect.NoError(t, err)
	revision, err := settings.ParseRevisionNumber(strings.TrimPrefix(location, "/changes/"))
	expect.NoError(t, err)
	s.decide(t, `{"registered":false,"current":`+revision.String()+`,"refused":[],"removed":[]}`)
	expect.Equal(t, "result", s.as(t, get(location)).body["result"], any("applied"))

	found := s.as(t, get("/domains/a.example."))
	wantAnswer(t, "get", found, http.StatusOK, "")
	expect.Equal(t, "ETag", found.header.Get("ETag"), `"`+revision.String()+`"`)
	expect.Equal(t, "domain with its values", found.body, map[string]any{"domain": "a.example", "nextHop": "mail.a.example", "spamLevel": 5.0})
	changed := s.as(t, put("/domains/a.example", goodBody, "If-Match", found.header.Get("ETag")))
	wantAnswer(t, "change", changed, http.StatusAccepted, "")
	wantAnswer(t, "change with the old tag", s.as(t, put("/domains/a.example", goodBody, "If-Match", found.header.Get("ETag"))), http.StatusPreconditionFailed, "domain-changed")

	expect.Equal(t, "number of domains", s.as(t, get("/domains")).count(t, "domains"), 1)
	older, newer := stored.body["revision"], changed.body["revision"]
	expect.Equal(t, "all changes", s.as(t, get("/changes?domain=a.example")).revisions(), []any{newer, older})
	expect.Equal(t, "first page", s.as(t, get("/changes?domain=a.example&pageSize=1")).revisions(), []any{newer})
	before := strings.TrimPrefix(changed.header.Get("Location"), "/changes/")
	expect.Equal(t, "next page", s.as(t, get("/changes?domain=a.example&pageSize=1&before="+before)).revisions(), []any{older})
	expect.Equal(t, "name", s.as(t, get("/users/me")).body["name"], any("A Person"))
}

// The proxy adds the address of its caller at the end. So a value that the client sends stands before it.
func TestTheLogNamesTheSourceOfAChange(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	sent := put("/domains/a.example", goodBody, "If-None-Match", "*")
	sent.header["X-Forwarded-For"] = "198.51.100.9, 192.0.2.7"
	wantAnswer(t, "change", s.as(t, sent), http.StatusAccepted, "")
	for line := range strings.Lines(s.log.String()) {
		if strings.Contains(line, `"msg":"changeStored"`) {
			if !strings.Contains(line, `"account":"7","sourceAddress":"192.0.2.7"`) || strings.Contains(line, "198.51.100.9") {
				t.Errorf("the source is not in the line %s", line)
			}
			return
		}
	}
	t.Error("the log has no line for the change")
}

func TestAnswersToWrongRequests(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	wantAnswer(t, "add", s.as(t, put("/domains/a.example", goodBody, "If-None-Match", "*")), http.StatusAccepted, "")
	large := `{"nextHop":"` + strings.Repeat("a", 20000) + `","spamLevel":5}`
	withType := put("/domains/b.example", goodBody, "If-None-Match", "*")
	withType.header["Content-Type"] = "text/plain"
	both := put("/domains/a.example", goodBody, "If-None-Match", "*")
	both.header["If-Match"] = `"1"`
	tests := map[string]struct {
		call    call
		status  int
		problem string
	}{
		"add an existing domain":    {put("/domains/a.example", goodBody, "If-None-Match", "*"), 412, "domain-exists"},
		"change an absent domain":   {put("/domains/b.example", goodBody, "If-Match", `"1"`), 404, "not-found"},
		"tag of another kind":       {put("/domains/a.example", goodBody, "If-Match", `"abc"`), 412, "domain-changed"},
		"weak tag":                  {put("/domains/a.example", goodBody, "If-Match", "W/"+s.as(t, get("/domains/a.example")).header.Get("ETag")), 412, "domain-changed"},
		"no precondition":           {put("/domains/a.example", goodBody, "X", ""), 428, "precondition-required"},
		"both preconditions":        {both, 400, "malformed"},
		"list of tags":              {put("/domains/a.example", goodBody, "If-Match", `"1", "2"`), 400, "malformed"},
		"any tag":                   {put("/domains/a.example", goodBody, "If-Match", "*"), 400, "malformed"},
		"tag without quotes":        {put("/domains/a.example", goodBody, "If-Match", "1"), 400, "malformed"},
		"If-None-Match with a tag":  {put("/domains/a.example", goodBody, "If-None-Match", `"1"`), 400, "malformed"},
		"no JSON":                   {put("/domains/b.example", "{", "If-None-Match", "*"), 400, "malformed"},
		"a list":                    {put("/domains/b.example", "[]", "If-None-Match", "*"), 400, "malformed"},
		"null":                      {put("/domains/b.example", "null", "If-None-Match", "*"), 400, "malformed"},
		"two objects":               {put("/domains/b.example", goodBody+goodBody, "If-None-Match", "*"), 400, "malformed"},
		"unknown field":             {put("/domains/b.example", `{"nextHop":"h","spamLevel":5,"x":1}`, "If-None-Match", "*"), 400, "malformed"},
		"other case of a field":     {put("/domains/b.example", `{"NextHop":"h","spamLevel":5}`, "If-None-Match", "*"), 400, "malformed"},
		"too large":                 {put("/domains/b.example", large, "If-None-Match", "*"), 413, "too-large"},
		"other type of the body":    {withType, 415, "unsupported-media-type"},
		"absent domain":             {get("/domains/b.example"), 404, "not-found"},
		"no domain name":            {get("/domains/b"), 404, "not-found"},
		"a slash as the name":       {get("/domains/%2F"), 404, "not-found"},
		"absent change":             {get("/changes/1"), 404, "not-found"},
		"no revision number":        {get("/changes/x"), 404, "not-found"},
		"changes without a domain":  {get("/changes"), 400, "malformed"},
		"changes, page too large":   {get("/changes?domain=a.example&pageSize=101"), 400, "malformed"},
		"changes, page without end": {get("/changes?domain=a.example&pageSize=x"), 400, "malformed"},
		"changes before nothing":    {get("/changes?domain=a.example&before=0"), 400, "malformed"},
		"changes, no real query":    {get("/changes?domain=a.example&before=%zz"), 400, "malformed"},
		"changes, a semicolon":      {get("/changes?domain=a.example&before=7;x=1"), 400, "malformed"},
		"unknown path":              {get("/x"), 404, "not-found"},
		"unknown method":            {call{method: http.MethodDelete, path: "/domains/a.example"}, 405, "method-not-allowed"},
	}
	for name, test := range tests {
		wantAnswer(t, name, s.as(t, test.call), test.status, test.problem)
	}
	// RFC 9110, section 15.5.6: the answer names all methods of the path, also those of the other process.
	for request, methods := range map[string]string{
		"DELETE /domains/a.example": "GET, HEAD, PUT", "OPTIONS /domains/a.example": "GET, HEAD, PUT", "DELETE /domains/%2F": "GET, HEAD, PUT", "PUT /domains": "GET, HEAD",
		"POST /domains": "GET, HEAD", "PUT /users/me": "GET, HEAD", "PATCH /changes": "GET, HEAD", "DELETE /changes/1": "GET, HEAD",
	} {
		method, path, _ := strings.Cut(request, " ")
		got := s.as(t, call{method: method, path: path})
		wantAnswer(t, request, got, http.StatusMethodNotAllowed, "method-not-allowed")
		expect.Equal(t, request+", Allow", got.header.Get("Allow"), methods)
	}
	wantAnswer(t, "unknown path and method", s.as(t, call{method: http.MethodPost, path: "/x"}), http.StatusNotFound, "not-found")
	expect.Equal(t, "number of changes", s.as(t, get("/changes?domain=a.example")).count(t, "changes"), 1)
	expect.Equal(t, "number of domains", s.as(t, get("/domains")).count(t, "domains"), 1)
}

func TestWrongValuesNameEachField(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	tests := map[string]struct {
		domain, body, want string
	}{
		"domain":                      {"-a.example", goodBody, "domain not-a-domain-name"},
		"domain, only a slash":        {"%2F", goodBody, "domain not-a-domain-name"},
		"domain, a slash at its end":  {"a.example%2F", goodBody, "domain not-a-domain-name"},
		"domain, only a coded dot":    {"%2E", goodBody, "domain not-a-domain-name"},
		"next hop, not a name":        {"a.example", `{"nextHop":"a b","spamLevel":5}`, "nextHop not-a-next-hop"},
		"next hop, port":              {"a.example", `{"nextHop":"h:0","spamLevel":5}`, "nextHop port-out-of-range"},
		"next hop, gateway by name":   {"a.example", `{"nextHop":"mx.gateway.example","spamLevel":5}`, "nextHop is-the-gateway"},
		"next hop, address of a pod":  {"a.example", `{"nextHop":"10.42.0.9","spamLevel":5}`, "nextHop is-the-gateway"},
		"next hop, address in hex":    {"a.example", `{"nextHop":"0x7f000001","spamLevel":5}`, "nextHop not-a-next-hop"},
		"next hop, last part in hex":  {"a.example", `{"nextHop":"10.42.0.0X5:26","spamLevel":5}`, "nextHop not-a-next-hop"},
		"next hop, number":            {"a.example", `{"nextHop":7,"spamLevel":5}`, "nextHop not-a-next-hop"},
		"next hop, null":              {"a.example", `{"nextHop":null,"spamLevel":5}`, "nextHop required"},
		"next hop, empty":             {"a.example", `{"nextHop":"","spamLevel":5}`, "nextHop required"},
		"next hop, absent":            {"a.example", `{"spamLevel":5}`, "nextHop required"},
		"spam level, not offered":     {"a.example", `{"nextHop":"h","spamLevel":2}`, "spamLevel not-an-offered-level"},
		"spam level, zero":            {"a.example", `{"nextHop":"h","spamLevel":0}`, "spamLevel not-an-offered-level"},
		"spam level, between two":     {"a.example", `{"nextHop":"h","spamLevel":7}`, "spamLevel not-an-offered-level"},
		"spam level, too large":       {"a.example", `{"nextHop":"h","spamLevel":1e300}`, "spamLevel not-an-offered-level"},
		"spam level, no such number":  {"a.example", `{"nextHop":"h","spamLevel":1e999}`, "spamLevel not-an-offered-level"},
		"spam level, text":            {"a.example", `{"nextHop":"h","spamLevel":"high"}`, "spamLevel not-an-offered-level"},
		"spam level, number as text":  {"a.example", `{"nextHop":"h","spamLevel":"5"}`, "spamLevel not-an-offered-level"},
		"spam level, part":            {"a.example", `{"nextHop":"h","spamLevel":5.5}`, "spamLevel not-an-offered-level"},
		"spam level, null":            {"a.example", `{"nextHop":"h","spamLevel":null}`, "spamLevel required"},
		"spam level, absent":          {"a.example", `{"nextHop":"h"}`, "spamLevel required"},
		"all fields at the same time": {"a", `{}`, "domain not-a-domain-name, nextHop required, spamLevel required"},
	}
	for name, test := range tests {
		got := s.as(t, put("/domains/"+test.domain, test.body, "If-None-Match", "*"))
		wantAnswer(t, name, got, http.StatusUnprocessableEntity, "invalid-values")
		faults, _ := got.body["errors"].([]any)
		texts := make([]string, 0, len(faults))
		for _, fault := range faults {
			fields, _ := fault.(map[string]any)
			texts = append(texts, fmt.Sprint(fields["field"], " ", fields["code"]))
			if fields["detail"] == "" {
				t.Errorf("%s: no detail", name)
			}
		}
		expect.Equal(t, name, strings.Join(texts, ", "), test.want)
	}
	expect.Equal(t, "number of domains", s.as(t, get("/domains")).count(t, "domains"), 0)
}

// The contract has the type "number", and in JSON Schema 5.0 equals 5.
func TestASpamLevelCanHaveEachFormOfANumber(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	for form, want := range map[string]string{"1.0": "1", "5": "5", "5.0": "5", "50e-1": "5", "1e1": "10"} {
		name := "l" + strings.NewReplacer(".", "-").Replace(form) + ".example"
		got := s.as(t, put("/domains/"+name, `{"nextHop":"h","spamLevel":`+form+`}`, "If-None-Match", "*"))
		wantAnswer(t, form, got, http.StatusAccepted, "")
		expect.Equal(t, form, fmt.Sprint(got.body["newValues"]), "map[nextHop:h spamLevel:"+want+"]")
	}
}

// This value is from before the rule for a last label that is a number.
func TestAStoredNumberCanBeCorrected(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	const old = "0x7f000001"
	name, nameErr := settings.ParseDomainName("a.example")
	hop, hopErr := settings.ParseNextHop(old, settings.Gateway{})
	level, levelErr := settings.ParseSpamLevel(5)
	expect.NoError(t, errors.Join(nameErr, hopErr, levelErr))
	_, err := s.writer.Save(t.Context(), changes.SaveRequest{
		Actor:  actor.Actor{Issuer: "https://login.example", Subject: "7", Name: "A Person"},
		Domain: settings.Domain{Name: name, NextHop: hop, SpamLevel: level},
	})
	expect.NoError(t, err)

	list, _ := s.as(t, get("/domains")).body["domains"].([]any)
	if len(list) != 1 {
		t.Fatalf("domains = %v", list)
	}
	item, _ := list[0].(map[string]any)
	expect.Equal(t, "next hop in the list", item["nextHop"], any(old))
	tag := s.as(t, get("/domains/a.example")).header.Get("ETag")
	again := put("/domains/a.example", `{"nextHop":"`+old+`","spamLevel":10}`, "If-Match", tag)
	wantAnswer(t, "the same value again", s.as(t, again), http.StatusUnprocessableEntity, "invalid-values")
	wantAnswer(t, "correction", s.as(t, put("/domains/a.example", goodBody, "If-Match", tag)), http.StatusAccepted, "")
}

func TestOnlyAdministratorsPass(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	other := newProvider(t)
	bearer := func(claims map[string]any) string { return "Bearer " + s.provider.token(t, claims) }
	tests := map[string]struct {
		authorization string
		status        int
		problem       string
	}{
		"no token":                {"", 401, "unauthenticated"},
		"other scheme":            {"Basic YTpi", 401, "unauthenticated"},
		"token in other scheme":   {"Basic " + s.provider.token(t, nil), 401, "unauthenticated"},
		"scheme without a token":  {"Bearer ", 401, "unauthenticated"},
		"no real token":           {"Bearer abc", 401, "unauthenticated"},
		"expired":                 {bearer(map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), 401, "unauthenticated"},
		"other audience":          {bearer(map[string]any{"aud": "admin-ui"}), 401, "unauthenticated"},
		"no audience":             {bearer(map[string]any{"aud": nil}), 401, "unauthenticated"},
		"other issuer":            {bearer(map[string]any{"iss": "https://other.example"}), 401, "unauthenticated"},
		"key of another provider": {"Bearer " + sign(t, jose.RS256, other.key, s.provider.claims(nil)), 401, "unauthenticated"},
		"symmetric key":           {"Bearer " + sign(t, jose.HS256, []byte(strings.Repeat("k", 32)), s.provider.claims(nil)), 401, "unauthenticated"},
		"no person":               {bearer(map[string]any{"sub": nil}), 401, "unauthenticated"},
		"an empty person":         {bearer(map[string]any{"sub": ""}), 401, "unauthenticated"},
		"a person of spaces":      {bearer(map[string]any{"sub": " \t"}), 401, "unauthenticated"},
		"no role":                 {bearer(map[string]any{"roles": nil}), 403, "role-missing"},
		"other role":              {bearer(map[string]any{"roles": []string{"administrator", "User"}}), 403, "role-missing"},
		"roles as an object":      {bearer(map[string]any{"roles": map[string]any{"Administrator": true}}), 403, "role-missing"},
		"roles as a number":       {bearer(map[string]any{"roles": 7}), 403, "role-missing"},
		"role as one text":        {bearer(map[string]any{"roles": "Administrator"}), 200, ""},
		"scheme in lower case":    {"bearer " + s.provider.token(t, nil), 200, ""},
	}
	for name, test := range tests {
		sent := get("/domains")
		sent.header = map[string]string{"Authorization": test.authorization, "X-Forwarded-For": "192.0.2.7"}
		got := s.settings.send(t, sent)
		wantAnswer(t, name, got, test.status, test.problem)
		expect.Equal(t, name+", challenge", got.header.Get("WWW-Authenticate") != "", test.status == http.StatusUnauthorized)
	}
	sent := put("/domains/a.example", goodBody, "If-None-Match", "*")
	wantAnswer(t, "change without a token", s.settings.send(t, sent), http.StatusUnauthorized, "unauthenticated")
	sent.header["Authorization"] = bearer(map[string]any{"roles": nil})
	wantAnswer(t, "change without the role", s.settings.send(t, sent), http.StatusForbidden, "role-missing")
	expect.Equal(t, "number of domains", s.as(t, get("/domains")).count(t, "domains"), 0)

	log := s.log.String()
	expect.Equal(t, "rejections in the log", strings.Count(log, `"msg":"requestRejected"`), 20)
	expect.Equal(t, "rejections without a person", strings.Count(log, `"reason":"the token names no person: the claim sub is absent or empty"`), 3)
	wrongClaim := `"reason":"the claim with the roles is not text or a list of texts","account":"7","caller":"admin-ui"`
	expect.Equal(t, "rejections because of the type of the claim", strings.Count(log, wrongClaim), 2)
	for _, text := range []string{`"sourceAddress":"192.0.2.7"`, `"account":"7","caller":"admin-ui"`} {
		if !strings.Contains(log, text) {
			t.Errorf("the log does not have %s", text)
		}
	}
	if strings.Contains(log, "eyJ") {
		t.Error("the log has a token")
	}
}

// A name that the record of a change would refuse is no name (FR-020). So each person who passes the login can save.
func TestTheNameOfAPerson(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	for name, test := range map[string]struct {
		claims map[string]any
		want   string
	}{
		"name of the person": {map[string]any{"preferred_username": "person"}, "A Person"},
		"empty name":         {map[string]any{"name": "", "preferred_username": "person"}, "person"},
		"name of spaces":     {map[string]any{"name": " \t", "preferred_username": "person"}, "person"},
		"only spaces":        {map[string]any{"name": " ", "preferred_username": " "}, "7"},
		"no name":            {map[string]any{"name": nil}, "7"},
	} {
		header := map[string]string{"Authorization": "Bearer " + s.provider.token(t, test.claims)}
		sent := get("/users/me")
		sent.header = header
		expect.Equal(t, name, s.settings.send(t, sent).body["name"], any(test.want))
		sent = put("/domains/"+strings.ReplaceAll(name, " ", "-")+".example", goodBody, "If-None-Match", "*")
		maps.Copy(sent.header, header)
		wantAnswer(t, name+", save", s.settings.send(t, sent), http.StatusAccepted, "")
	}
}

// The signature is correct, but a claim has another type than OpenID Connect permits.
func TestATokenWithAClaimOfAnotherType(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	sent := get("/domains")
	sent.header = map[string]string{"Authorization": "Bearer " + s.provider.token(t, map[string]any{"name": 7})}
	wantAnswer(t, "name as a number", s.settings.send(t, sent), http.StatusUnauthorized, "unauthenticated")
}

func TestProviderIsAway(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.away.Store(true)
	wantAnswer(t, "before the first contact", s.as(t, get("/domains")), http.StatusServiceUnavailable, "unavailable")
	s.provider.away.Store(false)
	wantAnswer(t, "the provider is back", s.as(t, get("/domains")), http.StatusOK, "")
	s.provider.away.Store(true)
	wantAnswer(t, "known keys", s.as(t, get("/domains")), http.StatusOK, "")
}

// events gives the text of each log entry to a test that waits for one.
type events chan string

func (e events) Write(line []byte) (int, error) {
	var entry struct {
		Text string `json:"msg"`
	}
	err := json.Unmarshal(line, &entry)
	e <- entry.Text
	return len(line), err
}

func (e events) wait(t *testing.T, want string) {
	t.Helper()
	limit := time.After(10 * time.Second)
	for {
		select {
		case got := <-e:
			if got == want {
				return
			}
		case <-limit:
			t.Fatalf("the log has no entry %q", want)
		}
	}
}

// start plays the start of the service, and gives its log. The end of the test stops the service.
func (s *system) start(t *testing.T) events {
	t.Helper()
	return s.startWithin(t, time.Minute)
}

// startWithin takes the time limit for the tries.
func (s *system) startWithin(t *testing.T, limit time.Duration) events {
	t.Helper()
	log := make(events, 100)
	// The context of the test ends before its cleanup.
	ctx, stop := context.WithCancel(context.WithoutCancel(t.Context()))
	ended := make(chan error, 1)
	go func() { ended <- s.tokens.Load(ctx, platform.NewLogger(log, "test", slog.LevelInfo), limit) }()
	t.Cleanup(func() {
		// The service stops when one of its tasks ends.
		select {
		case err := <-ended:
			t.Errorf("the task ended before the service: %v", err)
		default:
			stop()
			expect.NoError(t, <-ended)
		}
	})
	return log
}

// A restart of the service must not end the work in an open session.
func TestProviderGoesAwayBeforeTheFirstRequest(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.start(t).wait(t, "keys of the identity provider loaded")
	s.provider.away.Store(true)
	wantAnswer(t, "first request", s.as(t, get("/domains")), http.StatusOK, "")
}

func TestProviderIsAwayAtTheStart(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.away.Store(true)
	log := s.start(t)
	log.wait(t, "the keys of the identity provider are absent, so each token gets 503")
	s.provider.away.Store(false)
	log.wait(t, "keys of the identity provider loaded")
	s.provider.away.Store(true)
	wantAnswer(t, "first request", s.as(t, get("/domains")), http.StatusOK, "")
}

// After the time limit, the first request loads the keys. The task goes on, because the service stops when one of its tasks ends.
func TestTheTriesAtTheStartHaveALimit(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.away.Store(true)
	// The first call gets no answer before the limit, so there is no second one, also on a slow computer.
	s.provider.silent.Store(true)
	s.startWithin(t, 100*time.Millisecond).wait(t, "no more tries at the start: the next request loads the keys of the identity provider")
	// This call goes on after the limit, and it can arrive later than the log entry.
	for end := time.Now().Add(10 * time.Second); s.provider.calls.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the service does not call the provider")
		}
	}
	close(s.provider.speak)
	// The first two waits of a loop without a limit are at most 3 s.
	time.Sleep(3500 * time.Millisecond)
	expect.Equal(t, "calls", s.provider.calls.Load(), int32(1))
	s.provider.away.Store(false)
	wantAnswer(t, "first request", s.as(t, get("/domains")), http.StatusOK, "")
}

// The provider can start after this service. Its tries until then must not delay the first request after the return.
func TestTheTriesAtTheStartDoNotStopARequest(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.away.Store(true)
	_ = s.start(t)
	// Five failures in a row open a circuit breaker.
	for end := time.Now().Add(20 * time.Second); s.provider.calls.Load() < 5; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the service does not try again")
		}
	}
	// The request must not share the end of the fifth try.
	time.Sleep(100 * time.Millisecond)
	s.provider.away.Store(false)
	wantAnswer(t, "first request", s.as(t, get("/domains")), http.StatusOK, "")
}

// The provider takes each connection and does not answer. The time limit of one call is 5 seconds.
func TestAllRequestsShareOneAttempt(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.silent.Store(true)
	sent := get("/domains")
	sent.header = map[string]string{"Authorization": "Bearer " + s.provider.token(t, nil)}
	began := time.Now()
	var requests sync.WaitGroup
	for range 12 {
		requests.Go(func() {
			wantAnswer(t, "no answer", s.settings.send(t, sent), http.StatusServiceUnavailable, "unavailable")
		})
	}
	requests.Wait()
	if duration := time.Since(began); duration > 8*time.Second {
		t.Errorf("the requests took %s", duration)
	}
	expect.Equal(t, "calls of the provider", s.provider.calls.Load(), int32(1))
}

// A caller that goes away does not end the attempt for the other ones.
func TestACallerThatGoesAwayDoesNotWait(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.silent.Store(true)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/domains", http.NoBody)
	request.Header.Set("Authorization", "Bearer "+s.provider.token(t, nil))
	var first, other sync.WaitGroup
	first.Go(func() { s.settings.read.ServeHTTP(httptest.NewRecorder(), request) })
	for end := time.Now().Add(3 * time.Second); s.provider.calls.Load() < 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the first caller starts no attempt")
		}
	}
	sent := get("/domains")
	sent.header = map[string]string{"Authorization": "Bearer " + s.provider.token(t, nil)}
	other.Go(func() { wantAnswer(t, "the other caller", s.settings.send(t, sent), http.StatusOK, "") })

	began := time.Now()
	leave()
	first.Wait()
	if duration := time.Since(began); duration > 3*time.Second {
		t.Errorf("the request took %s", duration)
	}
	close(s.provider.speak)
	other.Wait()
	expect.Equal(t, "calls of one attempt, for the settings and the keys", s.provider.calls.Load(), int32(2))
}

// A valid token needs no call of the provider. So the first wrong token after a fault must not get the answer for this fault.
func TestAWrongTokenAfterAFaultOfTheProvider(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	wantAnswer(t, "first contact", s.as(t, get("/domains")), http.StatusOK, "")
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	expect.NoError(t, err)
	unknownKey := sign(t, jose.RS256, other, s.provider.claims(nil))
	wrong := map[string]string{"no token": "abc", "other audience": s.provider.token(t, map[string]any{"aud": "admin-ui"})}
	ask := func(what, token string, status int, problem string) {
		t.Helper()
		sent := get("/domains")
		sent.header = map[string]string{"Authorization": "Bearer " + token}
		wantAnswer(t, what, s.settings.send(t, sent), status, problem)
	}
	rejections := func() int { return strings.Count(s.log.String(), `"msg":"requestRejected"`) }

	s.provider.away.Store(true)
	ask("unknown key, the provider is away", unknownKey, http.StatusServiceUnavailable, "unavailable")
	expect.Equal(t, "rejections after the fault", rejections(), 0)
	for what, token := range wrong {
		ask(what+", the provider is away", token, http.StatusUnauthorized, "unauthenticated")
	}
	ask("unknown key again, the provider is away", unknownKey, http.StatusServiceUnavailable, "unavailable")
	s.provider.away.Store(false)
	for what, token := range wrong {
		ask(what+", the provider is back", token, http.StatusUnauthorized, "unauthenticated")
	}
	expect.Equal(t, "rejections", rejections(), 2*len(wrong))
	ask("unknown key, the provider is back", unknownKey, http.StatusUnauthorized, "unauthenticated")
}

func TestCallsOfTheProviderCarryTheTrace(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	const first, second = "0af7651916cd43dd8448eb211c80319c", "4bf92f3577b34da6a3ce929d0e0e4736"
	sent := get("/domains")
	sent.header = map[string]string{"Traceparent": "00-" + first + "-b7ad6b7169203331-01", "Tracestate": "a=1,b=2"}
	wantAnswer(t, "first request", s.as(t, sent), http.StatusOK, "")
	id, state := s.provider.trace(t, "/.well-known/openid-configuration")
	expect.Equal(t, "trace of the settings of the provider", id+" "+state, first+" a=1,b=2")

	// An unknown key makes the library load the keys again. It must not use the trace of the first request.
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	expect.NoError(t, err)
	sent.header = map[string]string{
		"Traceparent":   "00-" + second + "-b7ad6b7169203331-01",
		"Authorization": "Bearer " + sign(t, jose.RS256, other, s.provider.claims(nil)),
	}
	loads := s.provider.calls.Load()
	wantAnswer(t, "unknown key", s.settings.send(t, sent), http.StatusUnauthorized, "unauthenticated")
	expect.Equal(t, "new loads of the keys", s.provider.calls.Load()-loads, int32(1))
	if id, _ := s.provider.trace(t, "/keys"); id == first {
		t.Error("the keys have the trace of an old request")
	}
}

func TestStoreIsAway(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	expect.NoError(t, s.database.Drop(t.Context()))
	for _, sent := range []call{get("/domains"), get("/domains/a.example"), get("/changes/1"), put("/domains/a.example", goodBody, "If-None-Match", "*")} {
		wantAnswer(t, sent.method+" "+sent.path, s.as(t, sent), http.StatusServiceUnavailable, "unavailable")
	}
	wantAnswer(t, "published list", s.published.send(t, get("/publishedRevisions")), http.StatusServiceUnavailable, "unavailable")
	expect.Equal(t, "entries that name the account, one warning and one answer for each request", strings.Count(s.log.String(), `"account":"7"`), 8)
	// The circuit breaker opens, and the answer stays the same.
	for range 6 {
		wantAnswer(t, "circuit breaker", s.as(t, get("/domains")), http.StatusServiceUnavailable, "unavailable")
	}
	if !strings.Contains(s.log.String(), "circuit breaker is open") {
		t.Error("the circuit breaker did not open")
	}
}

//go:embed testdata/damage.sql
var damage string

// A damaged row is a fault of this service. The caller gets no part of it, and the log has the cause.
func TestADamagedRowIsAFault(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	stored := s.as(t, put("/domains/a.example", goodBody, "If-None-Match", "*"))
	wantAnswer(t, "add", stored, http.StatusAccepted, "")
	tag := s.as(t, get("/domains/a.example")).header.Get("ETag")
	expect.NoError(t, s.database.Run(t.Context(), databasetest.Migration, damage))
	for i, sent := range []call{
		get("/domains"), get("/domains/a.example"), get("/changes?domain=a.example"), get(stored.header.Get("Location")),
		put("/domains/a.example", goodBody, "If-Match", tag),
	} {
		got := s.as(t, sent)
		wantAnswer(t, sent.method+" "+sent.path, got, http.StatusInternalServerError, "internal")
		if detail, isThere := got.body["detail"]; isThere {
			t.Errorf("%s: the answer names the cause: %v", sent.path, detail)
		}
		expect.Equal(t, "entries with the cause after "+sent.path, strings.Count(s.log.String(), `"msg":"request failed"`), i+1)
	}
}

func TestPublishedRevisions(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	tag := ""
	// Each question sends the tag of the answer before it, as a mail server does.
	wantList := func(what string, want map[string]any) {
		t.Helper()
		sent := get("/publishedRevisions")
		sent.header = map[string]string{"If-None-Match": tag}
		got := s.published.send(t, sent)
		wantAnswer(t, what, got, http.StatusOK, "")
		expect.Equal(t, what, got.body, want)
		tag = got.header.Get("ETag")
		sent.header["If-None-Match"] = tag
		wantAnswer(t, what+", unchanged", s.published.send(t, sent), http.StatusNotModified, "")
	}
	// add stores a domain and gives its revision, as a number of JSON and as a type.
	add := func(name string) (any, settings.RevisionNumber) {
		t.Helper()
		stored := s.as(t, put("/domains/"+name, goodBody, "If-None-Match", "*"))
		number := strings.TrimPrefix(stored.header.Get("Location"), "/changes/")
		wantAnswer(t, "before the publication", s.published.send(t, get("/publishedRevisions/"+number)), http.StatusNotFound, "not-found")
		_, err := s.worker.Publish(t.Context())
		expect.NoError(t, err)
		return stored.body["revision"], expect.Must(settings.ParseRevisionNumber(number))
	}
	wantRevision := func(number settings.RevisionNumber, want map[string]any) {
		t.Helper()
		got := s.published.send(t, get("/publishedRevisions/"+number.String()))
		wantAnswer(t, "revision", got, http.StatusOK, "")
		expect.Equal(t, "revision", got.body, want)
	}
	published := func(name string) any {
		return map[string]any{"domain": name, "nextHop": map[string]any{"host": "mail.a.example", "port": 25.0}, "spamLevel": 5.0}
	}

	wantList("empty list", map[string]any{"revisions": []any{}, "refused": []any{}})
	first, firstNumber := add("a.example")
	wantList("first revision", map[string]any{"current": first, "revisions": []any{first}, "refused": []any{}})
	wantRevision(firstNumber, map[string]any{"formatVersion": 1.0, "revision": first, "domains": []any{published("a.example")}})
	s.decide(t, `{"registered":false,"current":`+firstNumber.String()+`,"refused":[],"removed":[]}`)
	wantList("applied revision", map[string]any{"current": first, "newestApplied": first, "revisions": []any{first}, "refused": []any{}})

	second, secondNumber := add("b.example")
	wantRevision(secondNumber, map[string]any{
		"formatVersion": 1.0, "revision": second, "baseRevision": first, "domains": []any{published("a.example"), published("b.example")},
	})
	refused := `[{"revision":` + secondNumber.String() + `,"reason":"cannotStoreRevision"}]`
	s.decide(t, `{"registered":true,"current":`+firstNumber.String()+`,"refused":`+refused+`,"removed":[]}`)
	wantList("refused revision", map[string]any{"current": second, "newestApplied": first, "revisions": []any{first, second}, "refused": []any{second}})
	wantAnswer(t, "no number", s.published.send(t, get("/publishedRevisions/x")), http.StatusNotFound, "not-found")
}

// Without the circuit breaker, each request waits for the time limit of a provider that does not answer.
func TestTheCircuitBreakerOpens(t *testing.T) {
	t.Parallel()
	s := newSystem(t)
	s.provider.away.Store(true)
	for range 10 {
		wantAnswer(t, "no answer", s.as(t, get("/domains")), http.StatusServiceUnavailable, "unavailable")
	}
	expect.Equal(t, "calls of the provider", s.provider.calls.Load(), int32(5))
	s.provider.away.Store(false)
	wantAnswer(t, "open circuit breaker", s.as(t, get("/domains")), http.StatusServiceUnavailable, "unavailable")
	expect.Equal(t, "calls while the circuit breaker is open", s.provider.calls.Load(), int32(5))
	expect.Equal(t, "rejections in the log", strings.Count(s.log.String(), `"msg":"requestRejected"`), 0)
}
