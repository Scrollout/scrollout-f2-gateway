// Package revisions keeps the published settings of this mail server, in memory and on its disk.
//
// The order of its steps follows the models StatelessSettings and RefusedBase of the design.
package revisions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"strconv"
	"strings"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/levels"
)

// Number is the number of a revision. It is always positive, and 0 means "none".
type Number int64

func (n Number) String() string { return strconv.FormatInt(int64(n), 10) }

// ParseNumber accepts only the form that String gives.
func ParseNumber(text string) (Number, error) {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || number < 1 || Number(number).String() != text {
		return 0, fmt.Errorf("%q is not a revision number", text)
	}
	return Number(number), nil
}

// DomainName is a complete mail domain in lower case. The zero value is no name.
type DomainName struct {
	text string
}

func (d DomainName) String() string { return d.text }

// ParseDomainName accepts each case, because Postfix keeps the one that the sender wrote.
func ParseDomainName(text string) (DomainName, bool) {
	name := strings.ToLower(text)
	if !isName(name) || !strings.Contains(name, ".") {
		return DomainName{}, false
	}
	return DomainName{name}, true
}

// Domain has the settings of one hosted domain.
type Domain struct {
	NextHop NextHop
	Level   levels.Level
}

// NextHop is the server to which the gateway delivers the mail of a domain.
type NextHop struct {
	host string
	port uint16
}

// String is the form that Postfix reads. The brackets stop a lookup of MX records.
func (n NextHop) String() string { return "[" + n.host + "]:" + strconv.Itoa(int(n.port)) }

// Revision is one complete set of settings. It never changes.
type Revision struct {
	Number Number
	// The revision from which this one was built, or 0.
	Base    Number
	domains map[DomainName]Domain
	// Names the first field that this version does not know, or is nil.
	ignored error
}

// Domain looks for a hosted domain.
func (r *Revision) Domain(name DomainName) (Domain, bool) {
	domain, found := r.domains[name]
	return domain, found
}

// Reason says why this server refused a revision.
type Reason string

// The reasons of contracts/server-reports.tsp.
const (
	UnknownFormat       Reason = "unknownFormat"
	InvalidContent      Reason = "invalidContent"
	CannotStoreRevision Reason = "cannotStoreRevision"
	BaseRefused         Reason = "baseRefused"
)

// published is the model PublishedRevision of contracts/published-revisions.tsp.
type published struct {
	FormatVersion int    `json:"formatVersion"`
	Revision      Number `json:"revision"`
	BaseRevision  Number `json:"baseRevision"`
	Domains       []struct {
		Domain  string `json:"domain"`
		NextHop struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"nextHop"`
		SpamLevel int `json:"spamLevel"`
	} `json:"domains"`
}

// decode checks a published revision completely, so no later step can fail because of its content.
func decode(number Number, body []byte) (*Revision, Reason, error) {
	var format struct {
		FormatVersion int `json:"formatVersion"`
	}
	if err := json.Unmarshal(body, &format); err != nil {
		return nil, InvalidContent, err
	}
	// A published revision with another number is refused. config-api raises the number if this program must not ignore a new field.
	const formatVersion = 1
	if format.FormatVersion != formatVersion {
		return nil, UnknownFormat, fmt.Errorf("format version %d", format.FormatVersion)
	}
	var content published
	if err := json.Unmarshal(body, &content); err != nil {
		return nil, InvalidContent, err
	}
	if content.Revision != number || content.BaseRevision < 0 || content.BaseRevision >= number {
		return nil, InvalidContent, fmt.Errorf("it says that it is revision %d, built from %d", content.Revision, content.BaseRevision)
	}
	domains, err := content.domains()
	if err != nil {
		return nil, InvalidContent, err
	}
	return &Revision{Number: number, Base: content.BaseRevision, domains: domains, ignored: unknownField(body)}, "", nil
}

func (p *published) domains() (map[DomainName]Domain, error) {
	domains := make(map[DomainName]Domain, len(p.Domains))
	for _, domain := range p.Domains {
		name, valid := ParseDomainName(domain.Domain)
		// config-api publishes each name in lower case.
		if !valid || name.String() != domain.Domain {
			return nil, fmt.Errorf("%q is not the name of a domain", domain.Domain)
		}
		if _, twice := domains[name]; twice {
			return nil, fmt.Errorf("the domain %q occurs twice", domain.Domain)
		}
		settings, err := parseSettings(domain.NextHop.Host, domain.NextHop.Port, domain.SpamLevel)
		if err != nil {
			return nil, fmt.Errorf("domain %q: %w", domain.Domain, err)
		}
		domains[name] = settings
	}
	return domains, nil
}

// unknownField names the first field of a newer server, or gives nil. The content is correct for this version in all other points.
func unknownField(body []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(new(published))
}

func parseSettings(host string, port, number int) (Domain, error) {
	if address, err := netip.ParseAddr(host); err != nil || address.Zone() != "" {
		if !isName(host) {
			return Domain{}, fmt.Errorf("the next hop %q is not a name and not an address", host)
		}
	}
	if port < 1 || port > math.MaxUint16 {
		return Domain{}, fmt.Errorf("the port %d does not exist", port)
	}
	level, known := levels.Parse(number)
	if !known {
		return Domain{}, fmt.Errorf("the spam level %d does not exist", number)
	}
	return Domain{NextHop{host, uint16(port)}, level}, nil
}

// isName accepts only characters that are safe in an answer to Postfix. config-api checks the complete rules.
func isName(text string) bool {
	return text != "" && len(text) <= 253 && strings.Trim(text, "abcdefghijklmnopqrstuvwxyz0123456789-.") == "" &&
		!strings.HasPrefix(text, ".") && !strings.HasSuffix(text, ".") && !strings.Contains(text, "..")
}

// Decode reads a published revision and refuses each fault.
func Decode(number Number, body []byte) (*Revision, error) {
	revision, _, err := decode(number, body)
	return revision, err
}
