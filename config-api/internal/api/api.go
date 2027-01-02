// Package api joins the paths of all features to the settings API, to the published revisions and to the reports of the mail servers.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/changes"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/login"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/servers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/assert"
)

// API has the paths of all features.
type API struct {
	answers *answers.Answers
	login   *login.API
	changes *changes.API
	apply   *apply.API
	servers *servers.API
	gateway settings.Gateway
}

// New prepares the API. Only Write needs the gateway.
func New(logger *slog.Logger, opened *database.Database, tokens *login.Tokens, gateway settings.Gateway) (*API, error) {
	if err := errors.Join(
		assert.Present("logger", logger), assert.Present("opened", opened), assert.Present("tokens", tokens),
	); err != nil {
		return nil, err
	}
	written, err := answers.New(logger)
	if err != nil {
		return nil, err
	}
	loginAPI, err := login.NewAPI(logger, written, tokens)
	if err != nil {
		return nil, err
	}
	changeStore, err := changes.NewStore(opened)
	if err != nil {
		return nil, err
	}
	changeAPI, err := changes.NewAPI(logger, written, changeStore, gateway)
	if err != nil {
		return nil, err
	}
	publicationStore, err := apply.NewStore(opened)
	if err != nil {
		return nil, err
	}
	publicationAPI, err := apply.NewAPI(written, publicationStore)
	if err != nil {
		return nil, err
	}
	serverStore, err := servers.NewStore(opened)
	if err != nil {
		return nil, err
	}
	serverAPI, err := servers.NewAPI(logger, written, serverStore)
	if err != nil {
		return nil, err
	}
	return &API{answers: written, login: loginAPI, changes: changeAPI, apply: publicationAPI, servers: serverAPI, gateway: gateway}, nil
}

// Fault answers after an unexpected fault.
func (a *API) Fault(w http.ResponseWriter, r *http.Request) { a.answers.Fault(w, r) }

// routes are the functions for each method and path.
type routes = map[string]http.HandlerFunc

func newMux(parts ...routes) *http.ServeMux {
	mux := http.NewServeMux()
	for _, part := range parts {
		for pattern, handler := range part {
			mux.HandleFunc(pattern, handler)
		}
	}
	return mux
}

// Read has all methods that change nothing.
func (a *API) Read() http.Handler { return a.settings(a.login.Reads(), a.changes.Reads()) }

// Write has all methods that store something.
func (a *API) Write() (http.Handler, error) {
	// Without the gateway, a next hop could send the mail in a circle.
	if err := assert.Parameter("gateway", !a.gateway.IsEmpty(), "use settings.NewGateway"); err != nil {
		return nil, err
	}
	return a.settings(a.changes.Writes()), nil
}

// settings answers one part of the settings API. The other part runs in another process, but a client sees one API.
func (a *API) settings(own ...routes) http.Handler {
	return a.login.Authenticate(a.route(newMux(own...), newMux(a.login.Reads(), a.changes.Reads(), a.changes.Writes())))
}

// Published is for smtp-access. The mesh and the network policies allow only this caller.
func (a *API) Published() http.Handler {
	mux := newMux(a.apply.Reads())
	return a.route(mux, mux)
}

// Reports is for smtp-access, as Published. Its login stores the reports, so only the process type write has it.
func (a *API) Reports() http.Handler {
	mux := newMux(a.servers.Reports())
	return a.route(mux, mux)
}

// readSlash lets the domain name "/" reach the check of the name. http.ServeMux takes a coded slash alone for the end of the path,
// so no pattern finds it. Two slashes are as wrong as one, and a pattern finds them.
func readSlash(r *http.Request) {
	if strings.EqualFold(r.URL.EscapedPath(), "/domains/%2F") {
		r.URL.Path, r.URL.RawPath = "/domains///", "/domains/%2F%2F"
	}
}

// route gives also an unknown path or method an answer in the format of all errors. `complete` has each method of the API.
func (a *API) route(mux, complete *http.ServeMux) http.Handler {
	// A request ends before the proxy gives up.
	const requestTime = 10 * time.Second
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTime)
		defer cancel()
		// The log of the answer reads the pattern from the first request, so this one is not a copy.
		*r = *r.WithContext(ctx)
		readSlash(r)
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		if methods := methodsOf(complete, r); methods != nil {
			w.Header().Set("Allow", strings.Join(methods, ", "))
			a.answers.WriteProblem(w, r, answers.KindMethodNotAllowed, "")
			return
		}
		a.answers.WriteProblem(w, r, answers.KindNotFound, "")
	})
}

// methodsOf gives the methods that this path has.
func methodsOf(mux *http.ServeMux, r *http.Request) []string {
	var methods []string
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut} {
		other := *r
		other.Method = method
		if _, pattern := mux.Handler(&other); pattern != "" {
			methods = append(methods, method)
		}
	}
	return methods
}
