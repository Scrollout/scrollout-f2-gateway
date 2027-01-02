package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

// started runs the program and gives its exit code and its log.
func started(ctx context.Context, settings map[string]string) (code int, output string) {
	var out strings.Builder
	code = start(ctx, func(name string) (string, bool) { value, found := settings[name]; return value, found }, &out)
	return code, out.String()
}

// newSite gives correct settings. It also has a state port, which the program does not read: nothing listens there.
func newSite(t *testing.T) map[string]string {
	t.Helper()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"revisions":[],"refused":[]}`)
	}))
	t.Cleanup(source.Close)
	settings := map[string]string{
		"F2_SETTINGS_SOURCE": source.URL, "F2_SETTINGS_FOLDER": t.TempDir(),
		// Nothing answers there: a server also starts without the control plane.
		"F2_SERVER_NAME": "mail-1", "F2_REPORTS_ADDRESS": "http://127.0.0.1:1",
	}
	for _, name := range []string{"F2_POLICY_PORT", "F2_SOCKETMAP_PORT", "F2_MESSAGE_SETTINGS_PORT", "F2_STATE_PORT", "F2_HEALTH_PORT"} {
		settings[name] = expect.FreePort(t)
	}
	return settings
}

// ask sends a request of Postfix, and gives the start of the answer.
func ask(t *testing.T, port, request string, size int) string {
	t.Helper()
	connection := expect.Must(new(net.Dialer).DialContext(t.Context(), "tcp", "127.0.0.1:"+port))
	defer func() { _ = connection.Close() }()
	expect.NoError(t, connection.SetDeadline(time.Now().Add(5*time.Second)))
	_ = expect.Must(io.WriteString(connection, request))
	answer := make([]byte, size)
	_, err := io.ReadFull(connection, answer)
	expect.NoError(t, err)
	return string(answer)
}

func status(t *testing.T, method, port, path, body string) int {
	t.Helper()
	response, err := http.DefaultClient.Do(expect.Must(http.NewRequestWithContext(t.Context(), method, "http://127.0.0.1:"+port+path, strings.NewReader(body))))
	expect.NoError(t, err)
	expect.NoError(t, response.Body.Close())
	return response.StatusCode
}

// Without settings, the service answers on each port, and Postfix gets a temporary fault.
func TestTheServiceAnswersOnEachPort(t *testing.T) {
	t.Parallel()
	settings := newSite(t)
	var output string
	expect.Running(t, settings["F2_HEALTH_PORT"], func(ctx context.Context) (code int) {
		code, output = started(ctx, settings)
		return code
	}, func() {
		expect.Equal(t, "policy", ask(t, settings["F2_POLICY_PORT"], "request=smtpd_access_policy\nprotocol_state=RCPT\ninstance=1\nrecipient=u@a.example\n\n", 12), "action=451 4")
		expect.Equal(t, "socketmap", ask(t, settings["F2_SOCKETMAP_PORT"], "17:domains a.example,", 7), "16:TEMP")
		for _, path := range []string{"/x", "/revisionState"} {
			expect.Equal(t, path+" at the port for Rspamd", status(t, http.MethodGet, settings["F2_MESSAGE_SETTINGS_PORT"], path, ""), http.StatusNotFound)
		}
		connection, err := new(net.Dialer).DialContext(t.Context(), "tcp", "127.0.0.1:"+settings["F2_STATE_PORT"])
		if err == nil {
			_ = connection.Close()
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Errorf("state port: got %v, want a refused connection", err)
		}
		// Only the handler for Rspamd reads the body.
		expect.Equal(t, "message settings", status(t, http.MethodPost, settings["F2_MESSAGE_SETTINGS_PORT"], "/messageSettings", "x"), http.StatusBadRequest)
	})
	if !strings.Contains(output, `"msg":"service stops"`) || strings.Contains(output, "ends with an error") {
		t.Errorf("log = %s", output)
	}
}

// The name of the server is in the path of the report, and the address is the one of config-write.
func TestTheServiceReportsUnderItsNameToConfigWrite(t *testing.T) {
	t.Parallel()
	settings, asked := newSite(t), make(chan string, 1)
	reports := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.Method + " " + r.URL.Path:
		default:
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer reports.Close()
	settings["F2_REPORTS_ADDRESS"] = reports.URL
	expect.Running(t, settings["F2_HEALTH_PORT"], func(ctx context.Context) int {
		code, _ := started(ctx, settings)
		return code
	}, func() {
		select {
		case first := <-asked:
			expect.Equal(t, "first request to config-write", first, "GET /serverReports/mail-1")
		case <-time.After(10 * time.Second):
			t.Error("the service sends no request to config-write")
		}
	})
}

func TestAWrongStartNamesItsFault(t *testing.T) {
	t.Parallel()
	// Each start has its own ports, because one that fails late leaves its first ports open in this process.
	with := func(name, value string) map[string]string {
		changed := newSite(t)
		changed[name] = value
		return changed
	}
	used := expect.Must(new(net.ListenConfig).Listen(t.Context(), "tcp", ":0"))
	defer func() { _ = used.Close() }()
	_, port, err := net.SplitHostPort(used.Addr().String())
	expect.NoError(t, err)
	inUse := "open port: listen tcp :" + port + ": bind: address already in use"
	for name, test := range map[string]struct {
		settings map[string]string
		fault    string
	}{
		"no port":                      {with("F2_POLICY_PORT", ""), "F2_POLICY_PORT"},
		"source without http":          {with("F2_SETTINGS_SOURCE", "a.example"), "F2_SETTINGS_SOURCE"},
		"no folder":                    {with("F2_SETTINGS_FOLDER", "/absent"), "/absent"},
		"used policy port":             {with("F2_POLICY_PORT", port), inUse},
		"used socketmap port":          {with("F2_SOCKETMAP_PORT", port), inUse},
		"used port for Rspamd":         {with("F2_MESSAGE_SETTINGS_PORT", port), inUse},
		"no server name":               {with("F2_SERVER_NAME", ""), "F2_SERVER_NAME"},
		"wrong server name":            {with("F2_SERVER_NAME", "Mail_1"), "F2_SERVER_NAME"},
		"no reports address":           {with("F2_REPORTS_ADDRESS", ""), "F2_REPORTS_ADDRESS"},
		"reports address without http": {with("F2_REPORTS_ADDRESS", "config-write:8081"), "F2_REPORTS_ADDRESS"},
	} {
		// A service that starts in spite of its fault ends after this time, so the test sees it.
		limited, stop := context.WithTimeout(t.Context(), 2*time.Second)
		code, output := started(limited, test.settings)
		stop()
		if code != 1 || !strings.Contains(output, "ends with an error") || !strings.Contains(output, test.fault) {
			t.Errorf("%s: exit code %d, log %s", name, code, output)
		}
	}
}
