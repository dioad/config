package configcheck_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/config/configcheck"
)

type settings = map[string]any

func TestApplyRenames_MovesASettingToItsNewKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		rename     configcheck.Rename
		input      settings
		want       settings
		deprecated []configcheck.Finding
	}{
		{
			name:   "in the same block",
			rename: configcheck.Rename{From: "events.broker.url", To: "events.broker.broker-url"},
			input:  settings{"events": settings{"broker": settings{"url": "https://b", "topic": "t"}}},
			want:   settings{"events": settings{"broker": settings{"broker-url": "https://b", "topic": "t"}}},
			deprecated: []configcheck.Finding{
				{Path: "events.broker.url", Message: "is deprecated, use events.broker.broker-url"},
			},
		},
		{
			name:   "to a block that isn't there",
			rename: configcheck.Rename{From: "bootstrap.scopes", To: "management.claim.scopes"},
			input:  settings{"bootstrap": settings{"scopes": []any{"openid"}}},
			want:   settings{"bootstrap": settings{}, "management": settings{"claim": settings{"scopes": []any{"openid"}}}},
			deprecated: []configcheck.Finding{
				{Path: "bootstrap.scopes", Message: "is deprecated, use management.claim.scopes"},
			},
		},
		{
			name:   "a whole block",
			rename: configcheck.Rename{From: "agent-registry", To: "endpoint-directory"},
			input:  settings{"agent-registry": settings{"url": "https://r"}},
			want:   settings{"endpoint-directory": settings{"url": "https://r"}},
			deprecated: []configcheck.Finding{
				{Path: "agent-registry", Message: "is deprecated, use endpoint-directory"},
			},
		},
		{
			name: "in each list element, with a value that changed",
			rename: configcheck.Rename{
				From: "services[].service-type", To: "services[].edge-service",
				Values: map[string]string{"dns": "domain-s"},
			},
			input: settings{"services": []any{
				settings{"service-type": "dns"}, settings{"edge-service": "smtp"}, settings{"service-type": "imap"},
			}},
			want: settings{"services": []any{
				settings{"edge-service": "domain-s"}, settings{"edge-service": "smtp"}, settings{"edge-service": "imap"},
			}},
			deprecated: []configcheck.Finding{
				{Path: "services[0].service-type", Message: `is deprecated, use services[0].edge-service with the value "domain-s" in place of "dns"`},
				{Path: "services[2].service-type", Message: "is deprecated, use services[2].edge-service"},
			},
		},
		{
			name:   "in lists and maps inside each other",
			rename: configcheck.Rename{From: "exec[].routes[].max-bytes", To: "exec[].routes[].max-size"},
			input:  settings{"exec": []any{settings{"routes": settings{"dmarc": settings{"max-bytes": 1}}}}},
			want:   settings{"exec": []any{settings{"routes": settings{"dmarc": settings{"max-size": 1}}}}},
			deprecated: []configcheck.Finding{
				{Path: "exec[0].routes[dmarc].max-bytes", Message: "is deprecated, use exec[0].routes[dmarc].max-size"},
			},
		},
		{
			name:   "in a list of lists",
			rename: configcheck.Rename{From: "groups[][].old", To: "groups[][].new"},
			input:  settings{"groups": []any{[]any{settings{"old": 1}}}},
			want:   settings{"groups": []any{[]any{settings{"new": 1}}}},
			deprecated: []configcheck.Finding{
				{Path: "groups[0][0].old", Message: "is deprecated, use groups[0][0].new"},
			},
		},
		{
			name:   "in the list of maps a TOML file gives",
			rename: configcheck.Rename{From: "services[].old", To: "services[].new"},
			input:  settings{"services": []settings{{"old": 1}}},
			want:   settings{"services": []any{settings{"new": 1}}},
			deprecated: []configcheck.Finding{
				{Path: "services[0].old", Message: "is deprecated, use services[0].new"},
			},
		},
		{
			name:   "written in another case, as Decode accepts",
			rename: configcheck.Rename{From: "events.url", To: "events.broker-url"},
			input:  settings{"Events": settings{"URL": "https://b"}},
			want:   settings{"Events": settings{"broker-url": "https://b"}},
			deprecated: []configcheck.Finding{
				{Path: "events.url", Message: "is deprecated, use events.broker-url"},
			},
		},
		{
			name:   "over a new key that is null",
			rename: configcheck.Rename{From: "old", To: "new"},
			input:  settings{"old": 1, "new": nil},
			want:   settings{"new": 1},
			deprecated: []configcheck.Finding{
				{Path: "old", Message: "is deprecated, use new"},
			},
		},
		{
			name:   "not when it is null",
			rename: configcheck.Rename{From: "old", To: "new"},
			input:  settings{"old": nil, "new": 1},
			want:   settings{"new": 1},
		},
		{
			name:   "not when it isn't there",
			rename: configcheck.Rename{From: "services[].old", To: "services[].new"},
			input:  settings{"services": "not a list", "other": 1},
			want:   settings{"services": "not a list", "other": 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, deprecated, err := configcheck.ApplyRenames(tt.input, []configcheck.Rename{tt.rename})

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.deprecated, deprecated)
		})
	}
}

func TestApplyRenames_ReportsEverySettingGivenByBothNames(t *testing.T) {
	t.Parallel()

	got, deprecated, err := configcheck.ApplyRenames(settings{"services": []any{
		settings{"old": 1, "new": 2},
		settings{"old": 3},
		settings{"old": 4, "new": 4},
	}}, []configcheck.Rename{{From: "services[].old", To: "services[].new"}})

	var problems *configcheck.Error
	require.ErrorAs(t, err, &problems)
	assert.Equal(t, []configcheck.Finding{
		{Path: "services[0].old", Message: "is the old name of services[0].new, which is also set: remove services[0].old"},
		{Path: "services[2].old", Message: "is the old name of services[2].new, which is also set: remove services[2].old"},
	}, problems.Findings)
	assert.Equal(t, []configcheck.Finding{
		{Path: "services[1].old", Message: "is deprecated, use services[1].new"},
	}, deprecated)
	assert.Equal(t, settings{"services": []any{settings{"new": 2}, settings{"new": 3}, settings{"new": 4}}}, got,
		"the new key's value is kept, so the rest can still be checked")
}

func TestApplyRenames_AppliesInOrder(t *testing.T) {
	t.Parallel()

	got, _, err := configcheck.ApplyRenames(settings{"registry": settings{"url": "https://r"}}, []configcheck.Rename{
		{From: "registry", To: "directory"},
		{From: "directory.url", To: "directory.base-url"},
	})

	require.NoError(t, err)
	assert.Equal(t, settings{"directory": settings{"base-url": "https://r"}}, got)
}

func TestApplyRenames_LeavesItsInputAlone(t *testing.T) {
	t.Parallel()

	input := settings{"services": []any{settings{"old": 1}}, "block": settings{"old": 1}}

	_, _, err := configcheck.ApplyRenames(input, []configcheck.Rename{
		{From: "services[].old", To: "services[].new"},
		{From: "block.old", To: "block.new"},
	})

	require.NoError(t, err)
	assert.Equal(t, settings{"services": []any{settings{"old": 1}}, "block": settings{"old": 1}}, input)
}

func TestApplyRenames_LeavesAValueInTheWayForDecodeToReport(t *testing.T) {
	t.Parallel()

	got, _, err := configcheck.ApplyRenames(settings{"old": "debug", "log": "stderr"},
		[]configcheck.Rename{{From: "old", To: "log.level"}})
	require.NoError(t, err)

	var config struct {
		Log struct {
			Level string `mapstructure:"level"`
		} `mapstructure:"log"`
	}
	assert.ErrorContains(t, configcheck.Decode(got, &config), "log: ")
}

func TestApplyRenames_RejectsAMalformedRename(t *testing.T) {
	t.Parallel()

	for _, rename := range []configcheck.Rename{
		{},
		{From: "old"},
		{To: "new"},
		{From: "same", To: "same"},
		{From: "a..old", To: "a.new"},
		{From: "services[]", To: "listeners[]"},
		{From: "services[]", To: "services[].name"},
		{From: "services[]old", To: "services[]new"},
		{From: "services[0].old", To: "services[0].new"},
		{From: "services[].old", To: "new"},
		{From: "services[].old", To: "listeners[].old"},
		{From: ".old", To: "new"},
		{From: "tls", To: "tls.server"},
		{From: "tls.server", To: "tls"},
	} {
		t.Run(rename.From+" to "+rename.To, func(t *testing.T) {
			t.Parallel()

			_, _, err := configcheck.ApplyRenames(settings{}, []configcheck.Rename{rename})

			require.Error(t, err)
			var problems *configcheck.Error
			assert.NotErrorAs(t, err, &problems, "a mistake in the program isn't a problem with the config")
		})
	}
}

func ExampleApplyRenames() {
	type service struct {
		EdgeService string `mapstructure:"edge-service"`
	}
	var config struct {
		Services []service `mapstructure:"services"`
	}
	file := map[string]any{"services": []any{map[string]any{"service-type": "dns"}}}

	renamed, deprecated, err := configcheck.ApplyRenames(file, []configcheck.Rename{{
		From:   "services[].service-type",
		To:     "services[].edge-service",
		Values: map[string]string{"dns": "domain-s"},
	}})
	if err != nil {
		fmt.Println(err)
		return
	}
	for _, warning := range deprecated {
		fmt.Println("warning:", warning)
	}
	if err := configcheck.Decode(renamed, &config); err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("edge service:", config.Services[0].EdgeService)
	// Output:
	// warning: services[0].service-type: is deprecated, use services[0].edge-service with the value "domain-s" in place of "dns"
	// edge service: domain-s
}
