package main

import (
	"fmt"
	"strconv"
	"strings"
)

// withBlockedMCPPort makes the browser refuse its own connections to the MCP server, so pages can
// neither call nor detect it. Chromium keeps only the last of a repeated flag, so this merges with
// the user's flags, and drops any that would lift the block.
func withBlockedMCPPort(args []string, port int) []string {
	const (
		feature = "RestrictAbusePortsOnLocalhost"
		param   = "localhost_restrict_ports/"
		enable  = "--enable-features="
		disable = "--disable-features="
		allowed = "--explicitly-allowed-ports="
	)
	mcpPort := strconv.Itoa(port)
	ports := mcpPort
	var out, rest []string
	enabled := ""
	for i, arg := range args {
		if arg == "--" {
			rest = args[i:]
			break
		}
		switch {
		case strings.HasPrefix(arg, enable):
			ports = mcpPort
			enabled = filterList(arg[len(enable):], func(entry string) bool {
				if featureName(entry) != feature {
					return true
				}
				if _, value, ok := strings.Cut(entry, param); ok {
					value, _, _ = strings.Cut(value, "/")
					ports = value + "%2C" + mcpPort
				}
				return false
			})
		case strings.HasPrefix(arg, disable):
			out = append(out, disable+filterList(arg[len(disable):], func(entry string) bool {
				return featureName(entry) != feature
			}))
		case strings.HasPrefix(arg, allowed):
			out = append(out, allowed+filterList(arg[len(allowed):], func(entry string) bool {
				n, err := strconv.Atoi(strings.TrimSpace(entry))
				return err != nil || n != port
			}))
		default:
			out = append(out, arg)
		}
	}
	if enabled != "" {
		enabled += ","
	}
	out = append(out, fmt.Sprintf("%s%s%s:%s%s", enable, enabled, feature, param, ports))
	return append(out, rest...)
}

// featureName strips the default marker, field trial, and parameters from a feature list entry.
func featureName(entry string) string {
	name := strings.TrimPrefix(strings.TrimSpace(entry), "*")
	if i := strings.IndexAny(name, "<:"); i >= 0 {
		name = name[:i]
	}
	return name
}

func filterList(list string, keep func(string) bool) string {
	var kept []string
	for _, entry := range strings.Split(list, ",") {
		if entry != "" && keep(entry) {
			kept = append(kept, entry)
		}
	}
	return strings.Join(kept, ",")
}
