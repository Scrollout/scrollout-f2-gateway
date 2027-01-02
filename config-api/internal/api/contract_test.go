package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/go-jose/go-jose/v4"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/api"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database/databasetest"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/login"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

// provider is an identity provider for one test. It signs real tokens.
type provider struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	away   atomic.Bool
	// silent lets each request wait until the caller gives up, as a frozen server does, or until the test closes speak.
	silent atomic.Bool
	speak  chan struct{}
	calls  atomic.Int32
	// The headers of the last request for each path.
	headers sync.Map
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	expect.NoError(t, err)
	p := &provider{key: key, speak: make(chan struct{})}
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, r *http.Request, body any) {
		_ = p.calls.Add(1)
		if p.silent.Load() {
			select {
			case <-r.Context().Done():
				return
			case <-p.speak:
			}
		}
		if p.away.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write(expect.Must(json.Marshal(body)))
	}
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		write(w, r, map[string]any{
			"issuer": p.server.URL, "jwks_uri": p.server.URL + "/keys", "authorization_endpoint": p.server.URL,
			"token_endpoint": p.server.URL, "id_token_signing_alg_values_supported": []string{"none", "HS256", "RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		write(w, r, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
	})
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.headers.Store(r.URL.Path, r.Header.Clone())
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.server.Close)
	return p
}

// trace gives the trace ID and the state that the last request for a path carried.
func (p *provider) trace(t *testing.T, path string) (id, state string) {
	t.Helper()
	found, _ := p.headers.Load(path)
	header, _ := found.(http.Header)
	parts := strings.Split(header.Get("Traceparent"), "-")
	if len(parts) != 4 || len(parts[1]) != 32 {
		t.Errorf("%s got the traceparent %q", path, header.Get("Traceparent"))
		return "", ""
	}
	return parts[1], header.Get("Tracestate")
}

func sign(t *testing.T, algorithm jose.SignatureAlgorithm, key any, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: algorithm, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "1"))
	expect.NoError(t, err)
	payload, err := json.Marshal(claims)
	expect.NoError(t, err)
	signed, err := signer.Sign(payload)
	expect.NoError(t, err)
	token, err := signed.CompactSerialize()
	expect.NoError(t, err)
	return token
}

// claims are those of an administrator, with some other values. A nil value removes a claim.
func (p *provider) claims(other map[string]any) map[string]any {
	claims := map[string]any{
		"iss": p.server.URL, "sub": "7", "aud": "config-api", "azp": "admin-ui", "name": "A Person",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(), "roles": []string{"Administrator"},
	}
	maps.Copy(claims, other)
	maps.DeleteFunc(claims, func(_ string, value any) bool { return value == nil })
	return claims
}

func (p *provider) token(t *testing.T, other map[string]any) string {
	t.Helper()
	return sign(t, jose.RS256, p.key, p.claims(other))
}

// system runs all handlers of config-api and checks each answer against its contract.
type system struct {
	provider  *provider
	tokens    *login.Tokens
	database  *databasetest.Database
	worker    *apply.Store
	writer    *changes.Store
	log       *bytes.Buffer
	settings  contract
	published contract
	reports   contract
}

type contract struct {
	router routers.Router
	// One handler for reads, one for all other methods, as the proxy sends them.
	read, write http.Handler
}

func loadRouter(t *testing.T, file string) routers.Router {
	t.Helper()
	document, err := openapi3.NewLoader().LoadFromFile("../../../contracts/" + file)
	expect.NoError(t, err)
	expect.NoError(t, document.Validate(t.Context()))
	document.Servers = nil
	router, err := gorillamux.NewRouter(document)
	expect.NoError(t, err)
	return router
}

func newSystem(t *testing.T) *system {
	t.Helper()
	s := &system{provider: newProvider(t), database: databasetest.New(t), log: &bytes.Buffer{}}
	t.Cleanup(func() { expect.KnownSenders(t, s.log.String()) })
	s.worker = expect.Must(apply.NewStore(s.database.Open(t, databasetest.Worker)))
	logger := platform.NewLogger(s.log, "test", slog.LevelInfo)
	tokens := expect.Must(login.NewTokens(login.TokenRules{Issuer: s.provider.server.URL, Audience: "config-api", RoleClaim: "roles", Role: "Administrator"}))
	s.tokens = tokens
	gateway := expect.Must(settings.NewGateway([]string{"mx.gateway.example"}, []netip.Addr{netip.MustParseAddr("192.0.2.10")}, []netip.Prefix{netip.MustParsePrefix("10.42.0.0/16")}))
	reader := expect.Must(api.New(logger, s.database.Open(t, databasetest.Reader), tokens, gateway))
	writing := s.database.Open(t, databasetest.Writer)
	s.writer = expect.Must(changes.NewStore(writing))
	writer := expect.Must(api.New(logger, writing, tokens, gateway))
	s.settings = contract{loadRouter(t, "settings-api.openapi.yaml"), expect.Must(platform.Observe(logger, platform.ForwardedAddress, reader.Read(), reader.Fault)), expect.Must(platform.Observe(logger, platform.ForwardedAddress, expect.Must(writer.Write()), writer.Fault))}
	s.published = contract{router: loadRouter(t, "published-revisions.openapi.yaml"), read: expect.Must(platform.Observe(logger, platform.ConnectionAddress, reader.Published(), reader.Fault))}
	reports := expect.Must(platform.Observe(logger, platform.ConnectionAddress, writer.Reports(), writer.Fault))
	s.reports = contract{loadRouter(t, "server-reports.openapi.yaml"), reports, reports}
	return s
}

type call struct {
	method, path, body string
	header             map[string]string
}

type answer struct {
	status int
	header http.Header
	body   map[string]any
}

// count gives the length of a list.
func (a answer) count(t *testing.T, field string) int {
	t.Helper()
	list, isList := a.body[field].([]any)
	if !isList {
		t.Errorf("%s is not a list: %v", field, a.body)
	}
	return len(list)
}

// revisions gives the revision of each change in a list.
func (a answer) revisions() []any {
	list, _ := a.body["changes"].([]any)
	found := make([]any, 0, len(list))
	for _, item := range list {
		change, _ := item.(map[string]any)
		found = append(found, change["revision"])
	}
	return found
}

// send fails the test if the answer does not match the contract.
func (c contract) send(t *testing.T, sent call) answer {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), sent.method, sent.path, strings.NewReader(sent.body))
	if sent.body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range sent.header {
		request.Header.Set(name, value)
	}
	handler := c.write
	if sent.method == http.MethodGet {
		handler = c.read
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	c.validate(t, request, recorder)
	result := answer{status: recorder.Code, header: recorder.Header()}
	if recorder.Body.Len() > 0 {
		expect.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result.body))
	}
	return result
}

func (c contract) validate(t *testing.T, request *http.Request, recorder *httptest.ResponseRecorder) {
	t.Helper()
	// The router compares only path and method.
	plain := &http.Request{Method: request.Method, URL: &url.URL{Path: request.URL.Path}, Header: request.Header}
	route, parameters, err := c.router.FindRoute(plain)
	if err != nil {
		return // A path or method outside the contract. The test checks its answer itself.
	}
	err = openapi3filter.ValidateResponse(context.WithoutCancel(t.Context()), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: plain, PathParams: parameters, Route: route},
		Status:                 recorder.Code,
		Header:                 recorder.Header(),
		Body:                   io.NopCloser(bytes.NewReader(recorder.Body.Bytes())),
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	})
	if err != nil {
		t.Errorf("%s %s does not match the contract: %v", request.Method, request.URL.Path, err)
	}
}

// as adds a token of an administrator.
func (s *system) as(t *testing.T, sent call) answer {
	t.Helper()
	header := map[string]string{"Authorization": "Bearer " + s.provider.token(t, nil)}
	maps.Copy(header, sent.header)
	sent.header = header
	return s.settings.send(t, sent)
}

// decide sends the report of the only mail server. Then config-worker stores the results that come from it.
func (s *system) decide(t *testing.T, report string) {
	t.Helper()
	const path = "/serverReports/mail-1"
	sent := put(path, report, "If-None-Match", "*")
	if known := s.reports.send(t, get(path)); known.status == http.StatusOK {
		sent = put(path, report, "If-Match", known.header.Get("ETag"))
	}
	if got := s.reports.send(t, sent); got.status != http.StatusOK && got.status != http.StatusCreated {
		t.Fatalf("report: %d %v", got.status, got.body)
	}
	_, err := s.worker.StoreResults(t.Context())
	expect.NoError(t, err)
}

func wantAnswer(t *testing.T, name string, got answer, status int, problem string) {
	t.Helper()
	kind, _ := got.body["type"].(string)
	const page = "https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#"
	if got.status != status || strings.TrimPrefix(kind, page) != problem {
		t.Errorf("%s: %d %q %v, want %d %q", name, got.status, kind, got.body, status, problem)
	}
	description := expect.Must(os.ReadFile("../../../docs/problems.md"))
	if problem != "" && !strings.Contains(string(description), "\n## "+problem+"\n") {
		t.Errorf("%s: docs/problems.md does not describe %q", name, problem)
	}
	if instance, _ := got.body["instance"].(string); problem != "" && !strings.HasPrefix(instance, "urn:trace:") {
		t.Errorf("%s: instance = %q", name, instance)
	}
}

const goodBody = `{"nextHop":"mail.a.example:25","spamLevel":5}`

func put(path, body, name, value string) call {
	return call{method: http.MethodPut, path: path, body: body, header: map[string]string{name: value}}
}

func get(path string) call { return call{method: http.MethodGet, path: path} }
