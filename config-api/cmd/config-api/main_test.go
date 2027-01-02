package main

import (
	"strings"
	"testing"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/expect"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

func TestMain(m *testing.M) { expect.Program(m, main) }

// Each line is one JSON object, also the last one (constitution XVI and XXIX).
func TestTheLastErrorIsALogLine(t *testing.T) {
	t.Parallel()
	tests := map[string]expect.Start{
		"read, no settings":       {Service: "config-read", Arguments: []string{"read"}, Faults: []string{"F2_ISSUER", "F2_AUDIENCE", "F2_ROLE_CLAIM", "F2_ADMINISTRATOR_ROLE", "F2_SETTINGS_PORT", "F2_PUBLISHED_PORT", "F2_HEALTH_PORT", "F2_CERTIFICATE_FILE", "F2_KEY_FILE"}},
		"write, no settings":      {Service: "config-write", Arguments: []string{"write"}, Faults: []string{"F2_GATEWAY_ADDRESSES", "F2_CLUSTER_NETWORKS", "F2_REPORTS_PORT"}},
		"worker, no settings":     {Service: "config-worker", Arguments: []string{"worker"}, Faults: []string{"F2_HEALTH_PORT"}},
		"worker, wrong log level": {Service: "config-worker", Arguments: []string{"worker"}, Settings: []string{"F2_LOG_LEVEL=x"}, Faults: []string{"F2_LOG_LEVEL", "F2_HEALTH_PORT"}},
		"read, issuer without https": {Service: "config-read", Arguments: []string{"read"}, Settings: []string{
			"F2_ISSUER=login.example", "F2_AUDIENCE=a", "F2_ROLE_CLAIM=b", "F2_ADMINISTRATOR_ROLE=c",
			"F2_CERTIFICATE_FILE=d", "F2_KEY_FILE=e", "F2_SETTINGS_PORT=1", "F2_PUBLISHED_PORT=2", "F2_HEALTH_PORT=3",
		}, Faults: []string{"Issuer"}},
		"migration, wrong setting":  {Service: "config-migrate", Arguments: []string{"migrate"}, Settings: []string{"F2_LOG_LEVEL=x"}, Faults: []string{"F2_LOG_LEVEL"}},
		"migration, wrong database": {Service: "config-migrate", Arguments: []string{"migrate"}, Settings: []string{"PGPORT=x"}, Faults: []string{"PostgreSQL"}},
	}
	for name, test := range tests {
		_ = t.Run(name, func(t *testing.T) {
			t.Parallel()
			test.LogsItsFaults(t)
		})
	}
}

// A person gives the arguments, so this answer stays plain text.
func TestAWrongArgumentGetsPlainText(t *testing.T) {
	t.Parallel()
	if got := (expect.Start{Arguments: []string{"x"}}).Output(t); !strings.HasPrefix(got, "config-api: ") {
		t.Errorf("got %q", got)
	}
}

// A site with its own identity provider has no login host, so the chart gives an empty name for it.
func TestAnAbsentHostIsNoNameOfTheGateway(t *testing.T) {
	t.Parallel()
	given := map[string]string{
		"F2_GATEWAY_NAMES": ",admin.gateway.example,mx.gateway.example", "F2_GATEWAY_ADDRESSES": "192.0.2.10", "F2_CLUSTER_NETWORKS": "10.42.0.0/16",
	}
	gateway, err := readGateway(platform.NewConfig(func(name string) (string, bool) {
		value, found := given[name]
		return value, found
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = settings.ParseNextHop("mx.gateway.example", gateway); err == nil {
		t.Error("the gateway is its own next hop")
	}
}
