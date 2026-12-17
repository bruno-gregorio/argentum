package main

import (
	"strings"
	"testing"
)

func TestWithBlockedMCPPort(t *testing.T) {
	const block = "RestrictAbusePortsOnLocalhost:localhost_restrict_ports/"
	for _, tc := range []struct{ name, in, want string }{
		{"none", "--headless", "--headless --enable-features=" + block + "10787"},
		{"existing", "--enable-features=A,B", "--enable-features=A,B," + block + "10787"},
		{"empty", "--enable-features=", "--enable-features=" + block + "10787"},
		{"last wins", "--enable-features=A --enable-features=B", "--enable-features=B," + block + "10787"},
		{"keeps the user's ports", "--enable-features=" + block + "1%2C2,A", "--enable-features=A," + block + "1%2C2%2C10787"},
		{"cannot be disabled", "--disable-features=A,RestrictAbusePortsOnLocalhost", "--disable-features=A --enable-features=" + block + "10787"},
		{"cannot be allowed", "--explicitly-allowed-ports=1,10787", "--explicitly-allowed-ports=1 --enable-features=" + block + "10787"},
		{"positional URLs", "-- --enable-features=A", "--enable-features=" + block + "10787 -- --enable-features=A"},
	} {
		if got := strings.Join(withBlockedMCPPort(strings.Fields(tc.in), 10787), " "); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}
