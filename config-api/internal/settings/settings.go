package settings

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Scrollout/scrollout-f2-shared/assert"
)

// SpamLevel is 1 (strict), 5 or 10 (permissive).
type SpamLevel struct {
	level int
}

// Int gives the number of the level.
func (s SpamLevel) Int() int { return s.level }

// ParseSpamLevel accepts only an offered level.
func ParseSpamLevel(level int) (SpamLevel, error) {
	switch level {
	case 1, 5, 10:
		return SpamLevel{level}, nil
	default:
		return SpamLevel{}, FaultNotAnOfferedLevel
	}
}

// RevisionNumber is a time of the database clock in microseconds. It is always positive.
type RevisionNumber int64

func (r RevisionNumber) String() string { return strconv.FormatInt(int64(r), 10) }

// ParseRevisionNumber accepts only the form that String gives, so each number has one address.
func ParseRevisionNumber(text string) (RevisionNumber, error) {
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil || number < 1 || RevisionNumber(number).String() != text {
		return 0, fmt.Errorf("%q is not a revision number", text)
	}
	return RevisionNumber(number), nil
}

// IsRevision tests a parameter that must name a revision.
//
//assertions:check
func IsRevision(parameter string, number RevisionNumber) error {
	return assert.Parameter(parameter, number > 0, "use the number of a revision")
}

// ApplyResult is the state of a change.
type ApplyResult string

// All states of a change. Only Waiting and AppliedInPart can still change.
const (
	Waiting       ApplyResult = "waiting"
	AppliedInPart ApplyResult = "appliedInPart"
	Applied       ApplyResult = "applied"
	Failed        ApplyResult = "failed"
)

// ParseApplyResult reads a stored result.
func ParseApplyResult(text string) (ApplyResult, error) {
	switch result := ApplyResult(text); result {
	case Waiting, AppliedInPart, Applied, Failed:
		return result, nil
	default:
		return "", fmt.Errorf("%q is not an apply result", text)
	}
}

// Domain is one hosted domain with its settings.
type Domain struct {
	Name      DomainName
	NextHop   NextHop
	SpamLevel SpamLevel
}

// IsComplete is false if a part is a zero value, because such a part never passed its check.
func (d Domain) IsComplete() bool {
	return d.Name != DomainName{} && d.NextHop != NextHop{} && d.SpamLevel != SpamLevel{}
}

var errIncomplete = errors.New("a domain needs a name, a next hop and a spam level")

// Settings are all hosted domains, sorted by name. Each name occurs once. A value never changes.
type Settings struct {
	domains []Domain
}

// NewSettings refuses an incomplete domain, and a name that occurs twice.
func NewSettings(domains []Domain) (Settings, error) {
	if slices.ContainsFunc(domains, func(d Domain) bool { return !d.IsComplete() }) {
		return Settings{}, errIncomplete
	}
	sorted := slices.SortedFunc(slices.Values(domains), compareNames)
	for i := 1; i < len(sorted); i++ {
		if sorted[i].Name == sorted[i-1].Name {
			return Settings{}, fmt.Errorf("the domain %s occurs twice", sorted[i].Name)
		}
	}
	return Settings{sorted}, nil
}

// Domains gives a copy.
func (s Settings) Domains() []Domain { return slices.Clone(s.domains) }

// Find looks for a hosted domain. No domain has the zero value as its name.
func (s Settings) Find(name DomainName) (Domain, bool) {
	i, found := slices.BinarySearchFunc(s.domains, Domain{Name: name}, compareNames)
	if !found {
		return Domain{}, false
	}
	return s.domains[i], true
}

// With gives new settings in which this domain is added or replaced.
func (s Settings) With(domain Domain) (Settings, error) {
	if !domain.IsComplete() {
		return Settings{}, errIncomplete
	}
	domains := s.Domains()
	i, found := slices.BinarySearchFunc(domains, domain, compareNames)
	if found {
		domains[i] = domain
		return Settings{domains}, nil
	}
	return Settings{slices.Insert(domains, i, domain)}, nil
}

func compareNames(a, b Domain) int { return strings.Compare(a.Name.name, b.Name.name) }
