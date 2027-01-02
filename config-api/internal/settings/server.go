package settings

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/Scrollout/scrollout-f2-shared/assert"
)

// ServerName is the name of a mail server: the name of its Kubernetes node. Nothing changes its form.
type ServerName struct {
	name string
}

func (s ServerName) String() string { return s.name }

// ParseServerName accepts a DNS subdomain name in lower case (RFC 1123). As in Kubernetes, only the complete name has a limit.
func ParseServerName(text string) (ServerName, error) {
	const maxLength = 253
	pattern := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	if len(text) > maxLength || !pattern.MatchString(text) {
		return ServerName{}, fmt.Errorf("%q is not the name of a server", text)
	}
	return ServerName{text}, nil
}

// IsServer tests a parameter that must name a server.
//
//assertions:check
func IsServer(parameter string, server ServerName) error {
	return assert.Parameter(parameter, server != ServerName{}, "use the name of a server")
}

// ReportNumber is the number of the last report of a server, or of its removal. It is always positive, and only grows.
type ReportNumber int64

func (r ReportNumber) String() string { return strconv.FormatInt(int64(r), 10) }

// ParseReportNumber accepts only the form that String gives, so each number has one ETag.
func ParseReportNumber(text string) (ReportNumber, error) {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || number < 1 || ReportNumber(number).String() != text {
		return 0, fmt.Errorf("%q is not the number of a report", text)
	}
	return ReportNumber(number), nil
}

// RefusalReason says why a server refused a revision. A later version can add reasons, so it is no enumeration.
type RefusalReason struct {
	reason string
}

func (r RefusalReason) String() string { return r.reason }

// ParseRefusalReason accepts 1 to 64 letters.
func ParseRefusalReason(text string) (RefusalReason, error) {
	if !regexp.MustCompile(`^[A-Za-z]{1,64}$`).MatchString(text) {
		return RefusalReason{}, fmt.Errorf("%q is not a reason", text)
	}
	return RefusalReason{text}, nil
}

// ServerSettings says which settings a server uses.
type ServerSettings string

// All states of the settings of a server.
const (
	ServerNewest ServerSettings = "newest"
	ServerOlder  ServerSettings = "older"
	ServerFailed ServerSettings = "failed"
	ServerNone   ServerSettings = "none"
)

// ServerEventType is the kind of an audit entry of a server.
type ServerEventType string

// All events of a server.
const (
	ServerRegistered ServerEventType = "serverRegistered"
	ServerRemoved    ServerEventType = "serverRemoved"
)
