// Package servers keeps the last report of each mail server, and with it the server list.
// It answers the requests of smtp-access for them.
package servers

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/answers"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

// API answers with the servers of one store.
type API struct {
	logger  *slog.Logger
	answers *answers.Answers
	store   *Store
}

// NewAPI prepares the API.
func NewAPI(logger *slog.Logger, written *answers.Answers, store *Store) (*API, error) {
	if err := errors.Join(
		assert.Present("logger", logger), assert.Present("written", written), assert.Present("store", store),
	); err != nil {
		return nil, err
	}
	return &API{logger: logger, answers: written, store: store}, nil
}

// Reports are the functions for each method and path of the reports. Their port is only for smtp-access.
func (a *API) Reports() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /serverReports/{server}": a.getServerReport,
		"PUT /serverReports/{server}": a.putServerReport,
	}
}

// These types are the models of contracts/server-reports.tsp.
type reportStateBody struct {
	Registered bool `json:"registered"`
}

type reportAnswerBody struct {
	NewestApplied  settings.RevisionNumber `json:"newestApplied,omitempty"`
	CurrentRefused bool                    `json:"currentRefused"`
}

type refusedRevisionBody struct {
	Revision settings.RevisionNumber `json:"revision"`
	Reason   string                  `json:"reason"`
}

// quoteTag gives the strong ETag of a report.
func quoteTag(number settings.ReportNumber) string { return `"` + number.String() + `"` }

func (a *API) getServerReport(w http.ResponseWriter, r *http.Request) {
	server, err := settings.ParseServerName(r.PathValue("server"))
	if err != nil {
		a.answers.WriteProblem(w, r, answers.KindNotFound, "")
		return
	}
	state, err := a.store.State(r.Context(), server)
	if err != nil {
		a.answers.WriteFault(w, r, err)
		return
	}
	w.Header().Set("ETag", quoteTag(state.Number))
	a.answers.WriteOK(w, r, reportStateBody{state.IsRegistered})
}

func (a *API) putServerReport(w http.ResponseWriter, r *http.Request) {
	request, unknown, wrong := readRequest(w, r)
	if wrong != nil {
		a.reject(w, r, request.Server, wrong)
		return
	}
	result, err := a.store.Put(r.Context(), request)
	if err != nil {
		a.failPut(w, r, request.Server, err)
		return
	}
	if len(unknown) > 0 {
		a.logger.WarnContext(r.Context(), "reportFieldIgnored",
			slog.String("server", request.Server.String()), slog.String("field", cut(unknown[0])))
	}
	status := http.StatusOK
	if result.IsNew {
		status = http.StatusCreated
	}
	w.Header().Set("ETag", quoteTag(result.Number))
	a.answers.WriteJSON(w, r, status, reportAnswerBody{result.NewestApplied, result.CurrentRefused})
}

// failPut answers the faults that only a report has, and lets the common answers do the rest.
func (a *API) failPut(w http.ResponseWriter, r *http.Request, server settings.ServerName, err error) {
	switch {
	case errors.Is(err, ErrReportOutdated):
		a.reject(w, r, server, &rejection{answers.KindReportOutdated, "Ask for the number of the stored report."})
	case errors.Is(err, ErrNotRegistered):
		a.reject(w, r, server, &rejection{answers.KindInvalidReport, "This server is not registered. Send registered: false."})
	case errors.Is(err, ErrNotPublished):
		a.reject(w, r, server, &rejection{answers.KindInvalidReport, "A revision of the report is not published."})
	default:
		a.logRejection(r, server, answers.KindOf(err))
		a.answers.WriteFault(w, r, err)
	}
}

func (a *API) reject(w http.ResponseWriter, r *http.Request, server settings.ServerName, wrong *rejection) {
	a.logRejection(r, server, wrong.kind)
	a.answers.WriteProblem(w, r, wrong.kind, wrong.detail)
}

// logRejection names the server only if its name is valid. No proxy stands before this port, so the source is the connection.
func (a *API) logRejection(r *http.Request, server settings.ServerName, reason answers.Kind) {
	fields := []slog.Attr{slog.String("reason", string(reason)), slog.String("sourceAddress", platform.ConnectionAddress(r))}
	if settings.IsServer("server", server) == nil {
		fields = append(fields, slog.String("server", server.String()))
	}
	a.logger.LogAttrs(r.Context(), slog.LevelWarn, "reportRejected", fields...)
}

// cut limits a text that comes from outside.
func cut(text string) string {
	const maxCharacters = 64
	characters := []rune(text)
	return string(characters[:min(len(characters), maxCharacters)])
}
