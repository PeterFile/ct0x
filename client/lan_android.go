package main

import "agentworkspace/internal/remote/lan"

func init() {
	source := lan.PrefixSource(nativePrefixes)
	deviceNetwork = network{valid: source.Valid, discover: source.Discover}
}
