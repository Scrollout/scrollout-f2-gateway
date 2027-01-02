package settings

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/Scrollout/scrollout-f2-shared/expect"
)

func testGateway() Gateway {
	return expect.Must(NewGateway(
		[]string{"mx.gateway.example"},
		[]netip.Addr{netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("2001:db8::10")},
		[]netip.Prefix{netip.MustParsePrefix("10.42.0.0/16"), netip.MustParsePrefix("10.43.0.0/16")},
	))
}

func TestParseDomainName(t *testing.T) {
	t.Parallel()
	label63 := strings.Repeat("a", 63)
	// 3 labels of 63 characters and one of 61, with dots: 253 characters.
	longest := strings.Join([]string{label63, label63, label63, strings.Repeat("a", 61)}, ".")
	tests := []struct {
		text string
		want string
		err  error
	}{
		{"a.example", "a.example", nil},
		{"A.Example.", "a.example", nil},
		{"xn--mller-kva.example", "xn--mller-kva.example", nil},
		{"1.2.example", "1.2.example", nil},
		{"azAZ09.example", "azaz09.example", nil},
		{label63 + ".example", label63 + ".example", nil},
		{longest, longest, nil},
		{"", "", FaultRequired},
		{longest + "a", "", FaultNotADomainName},
		{label63 + "a.example", "", FaultNotADomainName},
		{"example", "", FaultNotADomainName},
		{".", "", FaultNotADomainName},
		{"a..example", "", FaultNotADomainName},
		{".a.example", "", FaultNotADomainName},
		{"a.example..", "", FaultNotADomainName},
		{"-a.example", "", FaultNotADomainName},
		{"a-.example", "", FaultNotADomainName},
		{"a_b.example", "", FaultNotADomainName},
		{"192.0.2.1", "", FaultNotADomainName},
		{"müller.example", "", FaultNotADomainName},
		{"a.example\n", "", FaultNotADomainName},
		{" a.example", "", FaultNotADomainName},
		{"<script>.example", "", FaultNotADomainName},
		{"user@a.example", "", FaultNotADomainName},
	}
	for _, test := range tests {
		_ = t.Run(test.text, func(t *testing.T) {
			t.Parallel()
			got, err := ParseDomainName(test.text)
			if got.String() != test.want || !errors.Is(err, test.err) {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestParseNextHop(t *testing.T) {
	t.Parallel()
	tests := []struct {
		text string
		want string
		err  error
	}{
		{"mail.a.example", "mail.a.example", nil},
		{"Mail.A.Example.:2525", "mail.a.example:2525", nil},
		{"mail.a.example:25", "mail.a.example", nil},
		{"mailserver", "mailserver", nil},
		{"192.0.2.1", "192.0.2.1", nil},
		{"192.0.2.1:65535", "192.0.2.1:65535", nil},
		{"2001:DB8:0::1", "2001:db8::1", nil},
		{"[2001:db8::1]", "2001:db8::1", nil},
		{"[2001:db8::1]:26", "[2001:db8::1]:26", nil},
		{"::ffff:192.0.2.1", "192.0.2.1", nil},
		{"", "", FaultRequired},
		{"mail.a.example:0", "", FaultPortOutOfRange},
		{"mail.a.example:65536", "", FaultPortOutOfRange},
		{"[2001:db8::1]:99999999999999999999", "", FaultPortOutOfRange},
		{"mail.a.example:", "", FaultNotANextHop},
		{"mail.a.example:+25", "", FaultNotANextHop},
		{":25", "", FaultNotANextHop},
		{"[192.0.2.1]:25", "", FaultNotANextHop},
		{"[2001:db8::1", "", FaultNotANextHop},
		{"[2001:db8::1]25", "", FaultNotANextHop},
		{"[mail.a.example]", "", FaultNotANextHop},
		{"fe80::1%eth0", "", FaultNotANextHop},
		{"192.0.2.256", "", FaultNotANextHop},
		{"mail a.example", "", FaultNotANextHop},
		{"mail.a.example]:25\nDATA", "", FaultNotANextHop},
	}
	for _, test := range tests {
		_ = t.Run(test.text, func(t *testing.T) {
			t.Parallel()
			got, err := ParseNextHop(test.text, testGateway())
			if !errors.Is(err, test.err) {
				t.Fatalf("got %q, %v", got, err)
			}
			if err == nil && got.String() != test.want {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestNextHopIsNotTheGateway(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"mx.gateway.example",
		"MX.gateway.example.:26",
		"localhost",
		"a.localhost",
		"192.0.2.10",
		"::ffff:192.0.2.10",
		"[2001:db8::10]:26",
		"10.42.7.1",
		"10.43.0.1",
		"127.0.0.2",
		"::1",
		"0.0.0.0",
		"::",
		"169.254.1.1",
		"fe80::1",
		"224.0.0.1",
		"ff02::1",
	} {
		if got, err := ParseNextHop(text, testGateway()); !errors.Is(err, FaultIsTheGateway) {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
}

// Postfix reads the last part of a name as a number in each of these forms.
func TestEndsInNumber(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"0x7f000001":           true,
		"0X7F000001.:26":       true,
		"172.30.25.0xa":        true,
		"10.42.0.0x5":          true,
		"mail.0x":              true,
		"mx1.a.example":        false,
		"0x7f000001.a.example": false,
		"mail.0xg":             false,
		"mail.x0":              false,
		"mail.a0x1":            false,
		"192.0.2.1":            false,
		"[2001:db8::1]:26":     false,
		"2001:db8::0:1":        false,
		"mail.a.example.:2525": false,
	} {
		hop, err := ParseNextHop(text, testGateway())
		if err != nil || hop.EndsInNumber() != want {
			t.Errorf("%s: %t, %v", text, hop.EndsInNumber(), err)
		}
	}
}

// The stored form of each accepted value is accepted again and does not change.
func FuzzParseDomainName(f *testing.F) {
	for _, seed := range []string{"a.example", "A.B.example.", "-a.example", "192.0.2.1"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		name, err := ParseDomainName(text)
		if err != nil {
			return
		}
		if again, err := ParseDomainName(name.String()); err != nil || again != name {
			t.Errorf("%q → %q → %q, %v", text, name, again, err)
		}
		if strings.ContainsAny(name.String(), " \r\n[]:@<>\"") {
			t.Errorf("%q is accepted", name)
		}
	})
}

func FuzzParseNextHop(f *testing.F) {
	for _, seed := range []string{"mail.a.example:26", "[2001:db8::1]:26", "::ffff:192.0.2.1", "192.0.2.1", "[::1]"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		hop, err := ParseNextHop(text, testGateway())
		if err != nil {
			return
		}
		if again, err := ParseNextHop(hop.String(), testGateway()); err != nil || again != hop {
			t.Errorf("%q → %q → %q, %v", text, hop, again, err)
		}
		// Postfix gets the host in brackets.
		if hop.Port() == 0 || strings.ContainsAny(hop.Host(), " \r\n[]@") {
			t.Errorf("%q is accepted", hop)
		}
	})
}

func TestParseSpamLevel(t *testing.T) {
	t.Parallel()
	for level := -1; level <= 11; level++ {
		got, err := ParseSpamLevel(level)
		if offered := slices.Contains([]int{1, 5, 10}, level); offered != (err == nil) {
			t.Errorf("level %d: %v", level, err)
		} else if offered && got.Int() != level {
			t.Errorf("level %d: %d", level, got.Int())
		}
	}
}

func FuzzParseRevisionNumber(f *testing.F) {
	for _, seed := range []string{"1766757600000000", "0", "-1", "+1", "01", "9223372036854775808", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		number, err := ParseRevisionNumber(text)
		if err == nil && (number < 1 || number.String() != text) {
			t.Errorf("%q → %d", text, number)
		}
	})
}

func TestParseRevisionNumber(t *testing.T) {
	t.Parallel()
	if got, err := ParseRevisionNumber("9223372036854775807"); err != nil || got != 9223372036854775807 {
		t.Errorf("got %d, %v", got, err)
	}
	for _, text := range []string{"", "0", "-1", "+1", "01", " 1", "9223372036854775808", "1.0"} {
		if got, err := ParseRevisionNumber(text); err == nil {
			t.Errorf("%q → %d", text, got)
		}
	}
}

func TestParseApplyResult(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"waiting", "appliedInPart", "applied", "failed"} {
		if got, err := ParseApplyResult(text); err != nil || string(got) != text {
			t.Errorf("%q → %q, %v", text, got, err)
		}
	}
	if _, err := ParseApplyResult("Applied"); err == nil {
		t.Error("an unknown result is accepted")
	}
}

func testDomain(t *testing.T, name, hop string, level int) Domain {
	t.Helper()
	domainName, nameErr := ParseDomainName(name)
	nextHop, hopErr := ParseNextHop(hop, Gateway{})
	spamLevel, levelErr := ParseSpamLevel(level)
	if err := errors.Join(nameErr, hopErr, levelErr); err != nil {
		t.Fatal(err)
	}
	return Domain{domainName, nextHop, spamLevel}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	a, b, c := testDomain(t, "a.example", "h1", 1), testDomain(t, "b.example", "h1", 5), testDomain(t, "c.example", "h1", 10)
	base, err := NewSettings([]Domain{c, a})
	if err != nil {
		t.Fatal(err)
	}
	if got := expect.Must(base.With(b)).Domains(); !slices.Equal(got, []Domain{a, b, c}) {
		t.Errorf("added: %v", got)
	}
	changed := testDomain(t, "a.example", "h2", 10)
	if got := expect.Must(base.With(changed)).Domains(); !slices.Equal(got, []Domain{changed, c}) {
		t.Errorf("changed: %v", got)
	}
	if got := base.Domains(); !slices.Equal(got, []Domain{a, c}) {
		t.Errorf("the base changed: %v", got)
	}
	if got, found := base.Find(c.Name); !found || got != c {
		t.Errorf("Find = %v, %v", got, found)
	}
	if _, found := base.Find(b.Name); found {
		t.Error("Find gives an absent domain")
	}
	if _, err := NewSettings([]Domain{a, changed}); err == nil {
		t.Error("a name occurs twice")
	}
}
