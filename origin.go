package main

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode"
)

// parseOrigin accepts a canonical hosted HTTPS origin: lowercase ASCII DNS or
// IPv4, optional non-default port, no path, credentials, query or fragment.
func parseOrigin(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("hosted origin required")
	}
	if raw != strings.TrimSpace(raw) || strings.ContainsAny(raw, " \t\r\n") {
		return "", errors.New("origin must be a canonical https URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", errors.New("origin must be https://host or https://host:port")
	}
	if strings.HasSuffix(u.Host, ":443") {
		return "", errors.New("omit the default HTTPS port")
	}
	host := u.Hostname()
	if host == "" || host != strings.ToLower(host) {
		return "", errors.New("origin host must be lowercase ASCII")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() == nil {
			return "", errors.New("origin host must be a DNS name or IPv4 address")
		}
	} else {
		if strings.Contains(host, "*") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || !strings.Contains(host, ".") && host != "localhost" {
			return "", errors.New("origin host must be a DNS name or IPv4 address")
		}
		for _, r := range host {
			if r > unicode.MaxASCII || !(r == '.' || r == '-' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return "", errors.New("origin host must be a DNS name or IPv4 address")
			}
		}
	}
	if port := u.Port(); port != "" {
		if port == "443" {
			return "", errors.New("omit the default HTTPS port")
		}
		for _, r := range port {
			if r < '0' || r > '9' {
				return "", errors.New("invalid origin port")
			}
		}
	}
	return "https://" + u.Host, nil
}

func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Host
}
