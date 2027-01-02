// Package reports tells config-write which revision this mail server uses.
package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/revisions"
	"github.com/Scrollout/scrollout-f2-shared/assert"
)

// Reporter sends the reports of this server, one at a time. Only one goroutine may use it.
type Reporter struct {
	server string
	client *Client
	// The tag of the stored report. It is empty for a server that config-write never knew.
	// Without tagKnown, the next call asks for it.
	tag      string
	tagKnown bool
	// The last report and its time. It is nil if its storage failed.
	stored   []byte
	storedAt time.Time
}

// serverReport is the model ServerReport of contracts/server-reports.tsp.
type serverReport struct {
	Registered bool `json:"registered"`
	revisions.State
}

// New prepares the reports of the server with this name.
func New(logger *slog.Logger, server string, client *Client) (*Reporter, error) {
	if err := errors.Join(
		assert.Present("logger", logger), assert.Present("client", client),
		assert.Parameter("server", isServerName(server), "use a DNS subdomain name in lower case with at most 253 characters"),
	); err != nil {
		return nil, err
	}
	return &Reporter{server: server, client: client}, nil
}

// isServerName tests the rule of Kubernetes for the name of a node (RFC 1123). It has no limit for one label.
func isServerName(text string) bool {
	const maxName, lettersAndDigits = 253, "abcdefghijklmnopqrstuvwxyz0123456789"
	for label := range strings.SplitSeq(text, ".") {
		if label == "" || strings.Trim(label, lettersAndDigits+"-") != "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return len(text) <= maxName
}

// Report sends the state if it is new, if the last report is not stored, or if the last stored report is too old.
// After an error, the next call tries again.
func (r *Reporter) Report(ctx context.Context, state revisions.State) error {
	report, err := encode(state)
	if err != nil {
		return err
	}
	const interval = 10 * time.Second
	if bytes.Equal(report, r.stored) && time.Since(r.storedAt) < interval {
		return nil
	}
	r.stored = nil
	if !r.tagKnown {
		if r.tag, err = r.client.storedTag(ctx, r.server); err != nil {
			return err
		}
		r.tagKnown = true
	}
	got, err := r.client.replace(ctx, r.server, r.tag, report)
	if err != nil {
		// After any other fault, the report with this tag is still the stored one.
		r.tagKnown = !errors.Is(err, errLost)
		return err
	}
	if got.status == http.StatusPreconditionFailed {
		r.tagKnown = false
		return errors.New("send the report: a newer report or a removal is stored")
	}
	r.tag, r.stored, r.storedAt = got.tag, report, time.Now()
	return nil
}

// encode gives each list, also an empty one, because the contract needs both.
func encode(state revisions.State) ([]byte, error) {
	if state.Refused == nil {
		state.Refused = []revisions.RefusedRevision{}
	}
	if state.Removed == nil {
		state.Removed = []revisions.Number{}
	}
	report, err := json.Marshal(serverReport{Registered: false, State: state})
	if err != nil {
		return nil, fmt.Errorf("encode the report: %w", err)
	}
	return report, nil
}
