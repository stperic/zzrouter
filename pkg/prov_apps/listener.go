package prov_apps

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/stperic/zzrouter/pkg/config"
	"github.com/stperic/zzrouter/pkg/prov_apps/instance"
)

// RunUpstreamURL reads the canonical endpoint of one exact live run without
// acquiring a lease, starting a process or probing the endpoint.
func (m *ProviderAppManager) RunUpstreamURL(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	run, found := m.instances.Get(id)
	if !found || run.GetStatus() != instance.StatusRunning || run.Context().Err() != nil {
		return "", ErrProviderUnavailable
	}
	endpoint, _, err := m.Upstream(run)
	if err != nil {
		return "", err
	}
	current, present := m.instances.Get(id)
	if !present || current != run || run.GetStatus() != instance.StatusRunning || run.Context().Err() != nil {
		return "", ErrProviderUnavailable
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return endpoint, nil
}

func launchListener(svc config.ServiceConfig, parameters, environment map[string]string, port int, advertisedHost string) *instance.ListenerInfo {
	view := &instance.ListenerInfo{Scope: "unknown", Authentication: "unknown", Source: "launch_configuration"}
	if svc.Runtime == nil || svc.Runtime.Listener == nil || port < 1 {
		return view
	}
	declared := svc.Runtime.Listener
	host := declared.DefaultHost
	if value := environment[declared.HostEnvironment]; value != "" {
		host = value
	}
	if value := parameters[declared.HostParameter]; value != "" {
		host = value
	}
	hosts := strings.Split(host, ",")
	selected := -1
	for _, bind := range hosts {
		destination, scope, priority := listenerDestination(bind, advertisedHost)
		if destination == "" {
			// A partially understood declaration is not evidence of a usable endpoint.
			return &instance.ListenerInfo{Scope: "unknown", Authentication: "unknown", Source: "launch_configuration"}
		}
		if priority > selected {
			selected = priority
			view.Host, view.Scope = bind, scope
			view.URL = (&url.URL{Scheme: "http", Host: net.JoinHostPort(destination, strconv.Itoa(port))}).String()
		}
	}
	if len(hosts) > 1 {
		view.BindHosts = hosts
	}
	return view
}

// Prefer a specific interface over a wildcard, and a usable remote candidate over loopback.
// An unspecified address is a bind instruction, never a client destination.
func listenerDestination(host, advertised string) (destination, scope string, priority int) {
	if host == "localhost" {
		return host, "loopback", 0
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", "", 0
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return host, "loopback", 0
	}
	if !addr.IsUnspecified() {
		return host, "interface", 3
	}
	peer, err := netip.ParseAddr(advertised)
	if err == nil && peer.Unmap().Is4() == addr.Is4() && peer.IsGlobalUnicast() {
		return advertised, "all_interfaces", 2
	}
	if addr.Is6() {
		return "::1", "all_interfaces", 1
	}
	return "127.0.0.1", "all_interfaces", 1
}
