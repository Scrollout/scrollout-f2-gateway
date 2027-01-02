package reports

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/sony/gobreaker/v2"

	"github.com/Scrollout/scrollout-f2-shared/assert"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

// errLost says that config-write can have stored the report in spite of the error.
var errLost = errors.New("the answer is lost")

// Client sends to config-write. The mesh encrypts the calls. Only one goroutine may use it.
type Client struct {
	address string
	http    *http.Client
	breaker *gobreaker.CircuitBreaker[*answer]
}

type answer struct {
	status int
	// The number of the stored report, as an ETag.
	tag string
}

// NewClient prepares the calls to this address, e.g. http://config-write:8081.
func NewClient(address string) (*Client, error) {
	if err := assert.WebAddress("address", address); err != nil {
		return nil, err
	}
	const callTime = 2 * time.Second
	return &Client{
		address: strings.TrimSuffix(address, "/"),
		http:    &http.Client{Timeout: callTime},
		breaker: gobreaker.NewCircuitBreaker[*answer](gobreaker.Settings{
			Name:        "config-write",
			Timeout:     time.Second,
			ReadyToTrip: func(counts gobreaker.Counts) bool { return counts.ConsecutiveFailures >= 5 },
		}),
	}, nil
}

// storedTag asks for the number of the stored report. It is empty for a server that config-write never knew.
func (c *Client) storedTag(ctx context.Context, server string) (string, error) {
	got, err := c.call(ctx, http.MethodGet, server, nil, nil, http.StatusOK, http.StatusNotFound)
	if err != nil {
		return "", fmt.Errorf("fetch the number of the report: %w", err)
	}
	return got.tag, nil
}

// replace sends a report in place of the one with this tag. An empty tag means that it is the first one.
func (c *Client) replace(ctx context.Context, server, tag string, report []byte) (*answer, error) {
	header := http.Header{"Content-Type": {"application/json"}}
	if tag == "" {
		header.Set("If-None-Match", "*")
	} else {
		header.Set("If-Match", tag)
	}
	got, err := c.call(ctx, http.MethodPut, server, header, report, http.StatusOK, http.StatusCreated, http.StatusPreconditionFailed)
	if err != nil {
		return nil, fmt.Errorf("send the report: %w", err)
	}
	return got, nil
}

// call counts each answer without an expected status as a fault of config-write.
func (c *Client) call(ctx context.Context, method, server string, header http.Header, body []byte, expected ...int) (*answer, error) {
	return c.breaker.Execute(func() (*answer, error) {
		request, err := http.NewRequestWithContext(ctx, method, c.address+"/serverReports/"+server, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		maps.Copy(request.Header, header)
		response, err := c.http.Do(platform.PassTrace(request))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errLost, err)
		}
		// The header has all that this client needs. The read only lets the next call use the same connection.
		const maxAnswer = 1 << 20
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxAnswer))
		got, err := readAnswer(response, expected)
		return got, errors.Join(err, response.Body.Close())
	})
}

func readAnswer(response *http.Response, expected []int) (*answer, error) {
	if !slices.Contains(expected, response.StatusCode) {
		return nil, fmt.Errorf("answer %d", response.StatusCode)
	}
	got := &answer{status: response.StatusCode}
	if got.status != http.StatusOK && got.status != http.StatusCreated {
		return got, nil
	}
	got.tag = response.Header.Get("ETag")
	if got.tag == "" {
		return nil, fmt.Errorf("%w: answer %d without an ETag", errLost, got.status)
	}
	return got, nil
}
