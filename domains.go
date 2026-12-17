package main

import (
	"fmt"
	"slices"
)

// One address has one owner. Caddy refuses a config that lists a site twice, which would stop
// every later routing change, and an app must never take the dashboard's address.

// hostUser says what already answers on host ("" = nothing): the dashboard, or an app other than
// the service with id except.
func (a *App) hostUser(host string, except int64) string {
	if host == "" {
		return ""
	}
	if host == a.panelHost() {
		return "the dashboard"
	}
	services, _ := a.services()
	for _, s := range services {
		if s.ID != except && !s.IsDatabase() && !s.IsExternal() && slices.Contains(a.serviceHosts(s), host) {
			return s.Name
		}
	}
	return ""
}

// nameClash explains why a new app can't be called name: its default address is already in use.
// "" means it can.
func (a *App) nameClash(name string) string {
	host := a.serviceHosts(&Service{Name: name})[0]
	if by := a.hostUser(host, 0); by != "" {
		return fmt.Sprintf("its address %s is already used by %s; choose another name", host, by)
	}
	return ""
}

// domainClash reports the first address two things would share under these domain settings.
func (a *App) domainClash(panelDomain, baseDomain string) error {
	used := map[string]string{}
	if h := a.panelHostFor(panelDomain); h != "" {
		used[h] = "the dashboard"
	}
	services, err := a.services()
	if err != nil {
		return err
	}
	for _, s := range services {
		if s.IsDatabase() || s.IsExternal() {
			continue
		}
		for _, h := range a.hostsFor(s, baseDomain) {
			if by := used[h]; by != "" {
				return fmt.Errorf("%s would be used by both %s and %s", h, by, s.Name)
			}
			used[h] = s.Name
		}
	}
	return nil
}
