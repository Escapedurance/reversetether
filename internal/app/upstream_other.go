//go:build !windows

package app

func detectSystemProxies() (active, remembered string) { return "", "" }

func listLocalTCPListeners() []localListener { return nil }
