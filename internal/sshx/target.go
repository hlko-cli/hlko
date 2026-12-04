package sshx

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ParseTarget splits "host", "host:port" or "[v6]:port" into host and port,
// using defaultPort when none is given.
func ParseTarget(s string, defaultPort int) (string, int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, fmt.Errorf("server address is empty")
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("invalid port %q", p)
		}
		if h == "" {
			return "", 0, fmt.Errorf("server address is empty")
		}
		return h, port, nil
	}
	s = strings.Trim(s, "[]")
	if s == "" || strings.ContainsAny(s, " /@") {
		return "", 0, fmt.Errorf("invalid server address %q", s)
	}
	return s, defaultPort, nil
}
