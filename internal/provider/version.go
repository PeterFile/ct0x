package provider

import "strconv"

const (
	MinPiVersion    = "1.5.2"
	MinCodexVersion = "0.172.0"
)

func parseCanonicalSemver(raw string) ([3]int, bool) {
	var parts [3]int
	if raw == "" {
		return parts, false
	}
	seg := 0
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i < len(raw) && raw[i] != '.' {
			if raw[i] < '0' || raw[i] > '9' {
				return parts, false
			}
			continue
		}
		if seg >= 3 {
			return parts, false
		}
		tok := raw[start:i]
		if len(tok) == 0 || len(tok) > 4 {
			return parts, false
		}
		if len(tok) > 1 && tok[0] == '0' {
			return parts, false
		}
		n, err := strconv.Atoi(tok)
		if err != nil {
			return parts, false
		}
		parts[seg] = n
		seg++
		start = i + 1
	}
	if seg != 3 {
		return parts, false
	}
	return parts, true
}

func semverAtLeast(version, minVersion string) bool {
	v, ok := parseCanonicalSemver(version)
	if !ok {
		return false
	}
	m, ok := parseCanonicalSemver(minVersion)
	if !ok {
		return false
	}
	for i := 0; i < 3; i++ {
		if v[i] != m[i] {
			return v[i] > m[i]
		}
	}
	return true
}

func SupportsPiVersion(version string) bool {
	return semverAtLeast(version, MinPiVersion)
}

func SupportsCodexVersion(version string) bool {
	return semverAtLeast(version, MinCodexVersion)
}
