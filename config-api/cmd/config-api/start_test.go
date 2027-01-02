package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// site has correct settings for each process type. It also has a state port, which no process type reads: nothing listens there.
type site struct {
	settings map[string]string
	client   *http.Client
}

func newSite(t *testing.T) site {
	t.Helper()
	folder, roots := t.TempDir(), x509.NewCertPool()
	roots.AddCert(expect.WriteCertificate(t, folder, 1))
	settings := map[string]string{
		"F2_ISSUER": "https://127.0.0.1:1", "F2_AUDIENCE": "config-api", "F2_ROLE_CLAIM": "roles", "F2_ADMINISTRATOR_ROLE": "Administrator",
		"F2_CERTIFICATE_FILE": filepath.Join(folder, "tls.crt"), "F2_KEY_FILE": filepath.Join(folder, "tls.key"),
		"F2_GATEWAY_NAMES": "mx.gateway.example", "F2_GATEWAY_ADDRESSES": "192.0.2.10", "F2_CLUSTER_NETWORKS": "10.42.0.0/16",
	}
	for _, name := range []string{"F2_HEALTH_PORT", "F2_SETTINGS_PORT", "F2_PUBLISHED_PORT", "F2_REPORTS_PORT", "F2_STATE_PORT"} {
		settings[name] = expect.FreePort(t)
	}
	return site{settings, &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "part.f2.svc", MinVersion: tls.VersionTLS12},
	}}}
}

// status asks the port with this setting.
func (s site) status(t *testing.T, method, scheme, port, path, token string) int {
	t.Helper()
	address := scheme + "://127.0.0.1:" + s.settings[port] + path
	request := expect.Must(http.NewRequestWithContext(t.Context(), method, address, http.NoBody))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := s.client.Do(request)
	expect.NoError(t, err)
	expect.NoError(t, response.Body.Close())
	return response.StatusCode
}

// closed needs a refused connection at each port with these settings.
func (s site) closed(t *testing.T, ports ...string) {
	t.Helper()
	for _, port := range ports {
		connection, err := new(net.Dialer).DialContext(t.Context(), "tcp", "127.0.0.1:"+s.settings[port])
		if err == nil {
			_ = connection.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Errorf("%s: got %v, want a refused connection", port, err)
		}
	}
}

// provider is an identity provider that starts after the service.
type provider struct {
	*httptest.Server

	key  *rsa.PrivateKey
	runs atomic.Bool
	// It gets a value when the provider gives its keys.
	loaded chan struct{}
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	p := &provider{key: expect.Must(rsa.GenerateKey(rand.Reader, 2048)), loaded: make(chan struct{}, 1)}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.runs.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var body any = map[string]any{"issuer": p.URL, "jwks_uri": p.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}}
		if r.URL.Path == "/keys" {
			body = jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: p.key.Public(), KeyID: "1", Algorithm: "RS256", Use: "sig"}}}
			select {
			case p.loaded <- struct{}{}:
			default:
			}
		}
		_, _ = w.Write(expect.Must(json.Marshal(body)))
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) token(t *testing.T, role string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithHeader("kid", "1"))
	expect.NoError(t, err)
	signed, err := signer.Sign(expect.Must(json.Marshal(map[string]any{
		"iss": p.URL, "sub": "7", "aud": "config-api", "exp": time.Now().Add(time.Minute).Unix(), "roles": []string{role},
	})))
	expect.NoError(t, err)
	return expect.Must(signed.CompactSerialize())
}

// journal is the log of a service that still runs.
type journal struct {
	mutex sync.Mutex
	text  strings.Builder
}

func (j *journal) Write(line []byte) (int, error) {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return j.text.Write(line)
}

func (j *journal) String() string {
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return j.text.String()
}

func (j *journal) wait(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(j.String(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the log has no entry %q: %s", text, j)
		}
	}
}

// started runs the program and gives its exit code and its text for a person.
func started(ctx context.Context, log io.Writer, settings map[string]string, arguments ...string) (code int, errorOutput string) {
	var faults strings.Builder
	code = program{
		lookup: func(name string) (string, bool) { value, found := settings[name]; return value, found },
		output: log, errorOutput: &faults,
	}.start(ctx, arguments)
	return code, faults.String()
}

// checkSettings needs an answer to the own method of this process, and a refusal of the other one. PostgreSQL stays away.
func (s site) checkSettings(t *testing.T, login *provider, own string, answer int, other string) {
	t.Helper()
	ask := func(method, token string) int {
		t.Helper()
		return s.status(t, method, "https", "F2_SETTINGS_PORT", "/domains/a.example", token)
	}
	administrator := login.token(t, "Administrator")
	expect.Equal(t, own+" without a token", ask(own, ""), http.StatusUnauthorized)
	expect.Equal(t, own+" before the start of the identity provider", ask(own, administrator), http.StatusServiceUnavailable)
	login.runs.Store(true)
	select {
	case <-login.loaded:
	case <-time.After(10 * time.Second):
		t.Fatal("the service does not load the keys of the identity provider before a request needs them")
	}
	login.Close()
	expect.Equal(t, own+" without the role, after the end of the identity provider", ask(own, login.token(t, "User")), http.StatusForbidden)
	expect.Equal(t, own+" with the role", ask(own, administrator), answer)
	expect.Equal(t, other+" with the role", ask(other, administrator), http.StatusMethodNotAllowed)
}

// checkReports needs the reports of the servers at their own port, and nowhere else. PostgreSQL stays away.
func (s site) checkReports(t *testing.T, administrator string) {
	t.Helper()
	const report = "/serverReports/mail-1"
	expect.Equal(t, "report at its own port", s.status(t, http.MethodGet, "http", "F2_REPORTS_PORT", report, ""), http.StatusServiceUnavailable)
	// A path of the settings API without a token would get 401, and a wrong method 405. So this port does not know these paths.
	for _, path := range []string{"/domains", "/domains/a.example", "/changes", "/publishedRevisions"} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			expect.Equal(t, method+" "+path+" at the port of the reports", s.status(t, method, "http", "F2_REPORTS_PORT", path, administrator), http.StatusNotFound)
		}
	}
	s.checkNoReports(t, "https", "F2_SETTINGS_PORT", administrator)
}

// checkNoReports needs a port that does not know the reports, also for an administrator.
func (s site) checkNoReports(t *testing.T, scheme, port, administrator string) {
	t.Helper()
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		expect.Equal(t, method+" of a report at "+port, s.status(t, method, scheme, port, "/serverReports/mail-1", administrator), http.StatusNotFound)
	}
}

// A service starts before PostgreSQL and the identity provider. Until they are there, it says so to its callers.
func TestEachServiceStartsAlone(t *testing.T) {
	t.Parallel()
	for process, check := range map[string]func(*testing.T, site, *provider, *journal){
		"read": func(t *testing.T, s site, login *provider, _ *journal) {
			t.Helper()
			expect.Equal(t, "list for the mail servers", s.status(t, http.MethodGet, "http", "F2_PUBLISHED_PORT", "/publishedRevisions", ""), http.StatusServiceUnavailable)
			s.checkSettings(t, login, http.MethodGet, http.StatusServiceUnavailable, http.MethodPut)
			administrator := login.token(t, "Administrator")
			s.checkNoReports(t, "https", "F2_SETTINGS_PORT", administrator)
			s.checkNoReports(t, "http", "F2_PUBLISHED_PORT", administrator)
			s.closed(t, "F2_REPORTS_PORT", "F2_STATE_PORT")
		},
		"write": func(t *testing.T, s site, login *provider, _ *journal) {
			t.Helper()
			// The request has no If-Match, so its answer needs no PostgreSQL.
			s.checkSettings(t, login, http.MethodPut, http.StatusPreconditionRequired, http.MethodGet)
			s.checkReports(t, login.token(t, "Administrator"))
			s.closed(t, "F2_PUBLISHED_PORT", "F2_STATE_PORT")
		},
		"worker": func(t *testing.T, s site, _ *provider, log *journal) {
			t.Helper()
			log.wait(t, `"msg":"the round failed and starts again"`)
			s.closed(t, "F2_SETTINGS_PORT", "F2_PUBLISHED_PORT", "F2_REPORTS_PORT", "F2_STATE_PORT")
		},
	} {
		_ = t.Run(process, func(t *testing.T) {
			t.Parallel()
			s, login, log := newSite(t), newProvider(t), &journal{}
			s.settings["F2_ISSUER"] = login.URL
			defer func() {
				if t.Failed() {
					t.Logf("log = %s", log)
				}
			}()
			var faults string
			expect.Running(t, s.settings["F2_HEALTH_PORT"], func(ctx context.Context) (code int) {
				code, faults = started(ctx, log, s.settings, process)
				return code
			}, func() { check(t, s, login, log) })
			expect.Equal(t, "text for a person", faults, "")
			output := log.String()
			if !strings.Contains(output, `"service":"config-`+process+`"`) || !strings.Contains(output, `"msg":"service stops"`) || strings.Contains(output, "ends with an error") {
				t.Errorf("log = %s", output)
			}
		})
	}
}

func TestAWrongStartNamesItsFault(t *testing.T) {
	t.Parallel()
	good := newSite(t).settings
	with := func(name, value string) map[string]string {
		changed := maps.Clone(good)
		changed[name] = value
		return changed
	}
	// The migration waits for PostgreSQL, but not after the end of its context.
	ended, stop := context.WithCancel(t.Context())
	stop()
	for name, test := range map[string]struct {
		process  string
		settings map[string]string
		fault    string
	}{
		"migration, wrong setting":   {"migrate", with("F2_LOG_LEVEL", "x"), "F2_LOG_LEVEL"},
		"migration, end of the wait": {"migrate", good, context.Canceled.Error()},
		"worker, no port":            {"worker", with("F2_HEALTH_PORT", ""), "F2_HEALTH_PORT"},
		"read, wrong issuer":         {"read", with("F2_ISSUER", "login.example"), "Issuer"},
		"read, no certificate":       {"read", with("F2_KEY_FILE", "/absent"), "/absent"},
		"write, wrong address":       {"write", with("F2_GATEWAY_ADDRESSES", "a"), "F2_GATEWAY_ADDRESSES"},
		"write, wrong network":       {"write", with("F2_CLUSTER_NETWORKS", "192.0.2.1"), "F2_CLUSTER_NETWORKS"},
		"write, no reports port":     {"write", with("F2_REPORTS_PORT", ""), "F2_REPORTS_PORT"},
		"write, wrong reports port":  {"write", with("F2_REPORTS_PORT", "65536"), "F2_REPORTS_PORT"},
	} {
		log := &journal{}
		code, _ := started(ended, log, test.settings, test.process)
		if output := log.String(); code != 1 || !strings.Contains(output, "ends with an error") || !strings.Contains(output, test.fault) {
			t.Errorf("%s: exit code %d, log %s", name, code, output)
		}
	}
	for _, arguments := range [][]string{nil, {"x"}, {"read", "write"}} {
		log := &journal{}
		if code, faults := started(ended, log, good, arguments...); code != 1 || log.String() != "" || !strings.HasPrefix(faults, "config-api: ") {
			t.Errorf("%q: exit code %d, log %q, text %q", arguments, code, log, faults)
		}
	}
}
