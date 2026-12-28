package speech

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// The reasons CheckBase refuses an address, in words for the screen.
var (
	errNotAnAddress = errors.New("The speech endpoint is not a valid address. It must look like https://api.openai.com/v1.")
	errClearText    = errors.New("The speech endpoint must start with https://. With http:// the speech key and Muse's answers " +
		"would cross the internet unencrypted. Only a server on your own network may use http://: " +
		"its IP address (like http://192.168.1.20:8000/v1), a .local name, or a name without dots.")
)

// CheckBase says why base may not be used as an endpoint, or nil when it may: https to any host, or
// http to one on the local network. Empty is DefaultBase. It looks only at the address as written: a
// name is never looked up, since what it resolves to can change after the check.
func CheckBase(base string) error {
	base = strings.TrimSpace(base)
	if base == "" {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil {
		// Not err: it quotes the address, which may hold a password.
		return errNotAnAddress
	}
	return checkURL(u)
}

func checkURL(u *url.URL) error {
	if u.Hostname() == "" {
		return errNotAnAddress
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if localHost(u.Hostname()) {
			return nil
		}
		return errClearText
	}
	return errNotAnAddress
}

// localHost is whether host is on the local network by its form alone: a loopback, private or
// link-local IP address, a .local name, or a single label like "nas".
func localHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if name, ok := strings.CutSuffix(host, ".local"); ok {
		return name != ""
	}
	return singleLabel(host)
}

// singleLabel is whether host is one plain label. A number is not: system resolvers read 134744072 and
// 0x8080808 as the IPv4 address 8.8.8.8. Nor is anything outside ASCII, where characters such as the
// ideographic full stop become dots when the name is looked up.
func singleLabel(host string) bool {
	letter := false
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z':
			letter = true
		case c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return letter && !strings.HasPrefix(host, "0x")
}
