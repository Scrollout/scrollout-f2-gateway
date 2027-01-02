// Package answers writes each answer of the APIs as JSON, and each error in the format of RFC 9457.
package answers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

// Answers writes the answers of all features.
type Answers struct {
	logger *slog.Logger
}

// New prepares the answers. The log gets each one that fails.
func New(logger *slog.Logger) (*Answers, error) {
	if err := assert.Present("logger", logger); err != nil {
		return nil, err
	}
	return &Answers{logger}, nil
}

// Kind is one type of error in contracts/common.tsp.
type Kind string

// All kinds.
const (
	KindUnauthenticated      Kind = "unauthenticated"
	KindRoleMissing          Kind = "role-missing"
	KindNotFound             Kind = "not-found"
	KindMalformed            Kind = "malformed"
	KindInvalidValues        Kind = "invalid-values"
	KindPreconditionRequired Kind = "precondition-required"
	KindDomainChanged        Kind = "domain-changed"
	KindDomainExists         Kind = "domain-exists"
	KindReportOutdated       Kind = "report-outdated"
	KindInvalidReport        Kind = "invalid-report"
	KindTooLarge             Kind = "too-large"
	KindUnsupportedMediaType Kind = "unsupported-media-type"
	KindMethodNotAllowed     Kind = "method-not-allowed"
	KindUnavailable          Kind = "unavailable"
	KindInternal             Kind = "internal"
)

// answerOf gives the status code and the title of each kind.
func answerOf(k Kind) (status int, title string) {
	answer := map[Kind]struct {
		status int
		title  string
	}{
		KindUnauthenticated:      {http.StatusUnauthorized, "Log in first"},
		KindRoleMissing:          {http.StatusForbidden, "The role Administrator is missing"},
		KindNotFound:             {http.StatusNotFound, "This resource does not exist"},
		KindMalformed:            {http.StatusBadRequest, "The request is not correct"},
		KindInvalidValues:        {http.StatusUnprocessableEntity, "Correct the values"},
		KindPreconditionRequired: {http.StatusPreconditionRequired, "State the version that this request replaces"},
		KindDomainChanged:        {http.StatusPreconditionFailed, "Another person changed this domain"},
		KindDomainExists:         {http.StatusPreconditionFailed, "This domain exists"},
		KindReportOutdated:       {http.StatusPreconditionFailed, "A newer report or a removal is stored"},
		KindInvalidReport:        {http.StatusUnprocessableEntity, "Correct the report"},
		KindTooLarge:             {http.StatusRequestEntityTooLarge, "The request is too large"},
		KindUnsupportedMediaType: {http.StatusUnsupportedMediaType, "Send application/json"},
		KindMethodNotAllowed:     {http.StatusMethodNotAllowed, "This resource does not have this method"},
		KindUnavailable:          {http.StatusServiceUnavailable, "Try again later"},
		KindInternal:             {http.StatusInternalServerError, "The request failed"},
	}[k]
	return answer.status, answer.title
}

// problem is the format of RFC 9457.
type problem struct {
	Type     string       `json:"type"`
	Title    string       `json:"title"`
	Status   int          `json:"status"`
	Detail   string       `json:"detail,omitempty"`
	Instance string       `json:"instance"`
	Errors   []ValueError `json:"errors,omitempty"`
}

// ValueError says what is wrong with one value of the request.
type ValueError struct {
	Field  string         `json:"field"`
	Code   settings.Fault `json:"code"`
	Detail string         `json:"detail"`
}

// WriteProblem answers with an error. The detail is for the caller, so it never names an internal cause.
func (a *Answers) WriteProblem(w http.ResponseWriter, r *http.Request, kind Kind, detail string, faults ...ValueError) {
	status, title := answerOf(kind)
	assert.Require(assert.Parameter("kind", status != 0, "use a kind of this package"))
	trace, _ := platform.TraceFrom(r.Context())
	content, err := json.Marshal(problem{
		Type:     "https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#" + string(kind),
		Title:    title,
		Status:   status,
		Detail:   detail,
		Instance: "urn:trace:" + trace.TraceID(),
		Errors:   faults,
	})
	assert.Require(err)
	a.send(w, r, "application/problem+json", status, content)
}

// KindOf gives the kind of the answer to an error of the database.
func KindOf(err error) Kind {
	switch {
	case errors.Is(err, database.ErrNotFound):
		return KindNotFound
	case database.IsUnavailable(err):
		return KindUnavailable
	default:
		return KindInternal
	}
}

// WriteFault answers an error of the database. Only the log has its cause.
func (a *Answers) WriteFault(w http.ResponseWriter, r *http.Request, err error) {
	kind := KindOf(err)
	if kind == KindUnavailable {
		a.logger.WarnContext(r.Context(), "the store does not answer", slog.Any("error", err))
	}
	if kind == KindInternal {
		a.logger.ErrorContext(r.Context(), "request failed", slog.Any("error", err))
	}
	a.WriteProblem(w, r, kind, "")
}

// Fault answers after an unexpected fault.
func (a *Answers) Fault(w http.ResponseWriter, r *http.Request) {
	a.WriteProblem(w, r, KindInternal, "")
}

// WriteOK answers with the body and the status 200.
func (a *Answers) WriteOK(w http.ResponseWriter, r *http.Request, body any) {
	a.WriteJSON(w, r, http.StatusOK, body)
}

// WriteJSON answers with the body and this status.
func (a *Answers) WriteJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	assert.Require(assert.Parameter("status", http.StatusText(status) != "", "use a status code of net/http"))
	content, err := json.Marshal(body)
	if err != nil {
		a.logger.ErrorContext(r.Context(), "encode the answer", slog.Any("error", err))
		a.Fault(w, r)
		return
	}
	a.send(w, r, "application/json", status, content)
}

func (a *Answers) send(w http.ResponseWriter, r *http.Request, contentType string, status int, content []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if _, err := w.Write(content); err != nil {
		a.logger.InfoContext(r.Context(), "the caller closed the connection", slog.Any("error", err))
	}
}
