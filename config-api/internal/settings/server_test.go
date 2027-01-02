package settings

import (
	"regexp"
	"strings"
	"testing"
)

// The pattern of ServerName in contracts/common.tsp. The limit of 253 characters comes on top.
var serverNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

var (
	reportNumberPattern  = regexp.MustCompile(`^[1-9]\d{0,18}$`)
	refusalReasonPattern = regexp.MustCompile(`^[A-Za-z]{1,64}$`)
)

const highestReportNumber = "9223372036854775807"

// longestServerName has 3 labels of 63 characters and one of 61, with dots: 253 characters.
func longestServerName() string {
	return strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("a", 61)
}

// No form is changed: the name on the list is the name of the node.
func TestParseServerNameAccepts(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"a",
		"0",
		"z9",
		"mail-1",
		"mail--1",
		"mail-1.a.example",
		"1.2.3",
		// Kubernetes limits only the complete name, and Linux permits 64 characters for the name of a host.
		strings.Repeat("a", 64),
		longestServerName(),
	} {
		if got, err := ParseServerName(text); err != nil || got.String() != text {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
}

func TestParseServerNameRefuses(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"",
		longestServerName() + "a",
		"Mail-1",
		"mail-Z",
		"-mail",
		"mail-",
		"mail-.example",
		"mail.-example",
		".",
		".mail",
		"mail.",
		"mail..example",
		"mail_1",
		"mail 1",
		" mail-1",
		"mail-1\n",
		"mail-1\x00",
		"mail/1",
		"mail:1",
		"mail`1",
		"mail{1",
		"mail@1",
		"müller",
		"<script>",
	} {
		if got, err := ParseServerName(text); err == nil || got != (ServerName{}) {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
}

func TestParseReportNumber(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]ReportNumber{
		"1":                 1,
		"10":                10,
		"1766757600000000":  1766757600000000,
		highestReportNumber: 9223372036854775807,
	} {
		if got, err := ParseReportNumber(text); err != nil || got != want || got.String() != text {
			t.Errorf("%q → %d, %v", text, got, err)
		}
	}
	for _, text := range []string{
		"", "0", "-1", "+1", "01", " 1", "1 ", "1\n", "1.0", "1e3", "1_000", "0x1", "a", "١", `"1"`,
		"9223372036854775808", "-9223372036854775808", "18446744073709551617",
	} {
		if got, err := ParseReportNumber(text); err == nil || got != 0 {
			t.Errorf("%q → %d, %v", text, got, err)
		}
	}
}

// A later version can add reasons, so each word of letters counts.
func TestParseRefusalReason(t *testing.T) {
	t.Parallel()
	longest := strings.Repeat("a", 64)
	for _, text := range []string{
		"unknownFormat", "invalidContent", "cannotStoreRevision", "baseRefused", "aReasonOfALaterVersion",
		"a", "z", "A", "Z", longest,
	} {
		if got, err := ParseRefusalReason(text); err != nil || got.String() != text {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
	for _, text := range []string{
		"", longest + "a", "base refused", "base-refused", "base_refused", "reason1", " baseRefused", "baseRefused\n",
		"a\x00", "a@", "a[", "a`", "a{", "größe", "<script>",
	} {
		if got, err := ParseRefusalReason(text); err == nil || got != (RefusalReason{}) {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
}

func FuzzParseServerName(f *testing.F) {
	for _, seed := range []string{"mail-1", "mail-1.a.example", "Mail-1", "mail-1.", "-a", "a\n", "", longestServerName(), longestServerName() + "a"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		name, err := ParseServerName(text)
		valid := len(text) <= 253 && serverNamePattern.MatchString(text)
		if valid != (err == nil) || valid && name.String() != text {
			t.Errorf("%q → %q, %v", text, name, err)
		}
	})
}

func FuzzParseReportNumber(f *testing.F) {
	for _, seed := range []string{"1766757600000000", "0", "-1", "+1", "01", highestReportNumber, "9223372036854775808", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		number, err := ParseReportNumber(text)
		// Two numbers with the same count of digits have the same order as their texts.
		valid := reportNumberPattern.MatchString(text) && (len(text) < len(highestReportNumber) || text <= highestReportNumber)
		if valid != (err == nil) || valid && (number < 1 || number.String() != text) {
			t.Errorf("%q → %d, %v", text, number, err)
		}
	})
}

func FuzzParseRefusalReason(f *testing.F) {
	for _, seed := range []string{"baseRefused", "base refused", "reason1", "a\n", "", strings.Repeat("a", 64), strings.Repeat("a", 65)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		reason, err := ParseRefusalReason(text)
		valid := refusalReasonPattern.MatchString(text)
		if valid != (err == nil) || valid && reason.String() != text {
			t.Errorf("%q → %q, %v", text, reason, err)
		}
	})
}
