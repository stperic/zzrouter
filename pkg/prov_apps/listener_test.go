package prov_apps

import (
	"strings"
	"testing"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stretchr/testify/assert"
)

func TestLaunchListenerKeepsUnknownAndUsesEffectiveInputs(t *testing.T) {
	for _, test := range []struct {
		name                     string
		declaration              *config.ListenerConfig
		parameters, environment  map[string]string
		scope, host, destination string
	}{
		{name: "unknown", scope: "unknown"},
		{name: "default", declaration: &config.ListenerConfig{DefaultHost: "127.0.0.1"}, scope: "loopback", host: "127.0.0.1", destination: "http://127.0.0.1:8123"},
		{name: "environment", declaration: &config.ListenerConfig{HostEnvironment: "ENGINE_BIND", DefaultHost: "127.0.0.1"}, environment: map[string]string{"ENGINE_BIND": "0.0.0.0"}, scope: "all_interfaces", host: "0.0.0.0", destination: "http://127.0.0.1:8123"},
		{name: "parameter", declaration: &config.ListenerConfig{HostParameter: "host", HostEnvironment: "ENGINE_BIND", DefaultHost: "127.0.0.1"}, parameters: map[string]string{"host": "192.0.2.3"}, environment: map[string]string{"ENGINE_BIND": "0.0.0.0"}, scope: "interface", host: "192.0.2.3", destination: "http://192.0.2.3:8123"},
		{name: "hostname unresolved", declaration: &config.ListenerConfig{DefaultHost: "engine.invalid"}, scope: "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			view := launchListener(config.ServiceConfig{Runtime: &config.AppRuntimeConfig{Listener: test.declaration}}, test.parameters, test.environment, 8123, "")
			assert.Equal(t, test.scope, view.Scope)
			assert.Equal(t, test.host, view.Host)
			assert.Equal(t, test.destination, view.URL)
			assert.Equal(t, "unknown", view.Authentication, "a listener declaration alone cannot prove native authentication")
		})
	}
}

func TestLaunchListenerMultipleBindings(t *testing.T) {
	svc := config.ServiceConfig{Runtime: &config.AppRuntimeConfig{Listener: &config.ListenerConfig{HostParameter: "listen", DefaultHost: "127.0.0.1"}}}
	for _, tc := range []struct{ bind, advertised, url, scope string }{
		{"127.0.0.1,192.0.2.10", "127.0.0.1", "http://192.0.2.10:8188", "interface"},
		{"192.0.2.10,127.0.0.1", "", "http://192.0.2.10:8188", "interface"},
		{"::1,2001:db8::10", "", "http://[2001:db8::10]:8188", "interface"},
		{"0.0.0.0,::", "2001:db8::5", "http://[2001:db8::5]:8188", "all_interfaces"},
		{"::", "192.0.2.10", "http://[::1]:8188", "all_interfaces"},
		{"0.0.0.0", "192.0.2.10", "http://192.0.2.10:8188", "all_interfaces"},
		{"127.0.0.1", "192.0.2.10", "http://127.0.0.1:8188", "loopback"},
		{"127.0.0.1,invalid", "", "", "unknown"},
	} {
		t.Run(tc.bind, func(t *testing.T) {
			view := launchListener(svc, map[string]string{"listen": tc.bind}, nil, 8188, tc.advertised)
			assert.Equal(t, tc.url, view.URL)
			assert.Equal(t, tc.scope, view.Scope)
			if strings.Contains(tc.bind, ",") && tc.scope != "unknown" {
				assert.Equal(t, strings.Split(tc.bind, ","), view.BindHosts)
			}
		})
	}
}
