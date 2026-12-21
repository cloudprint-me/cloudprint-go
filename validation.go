package cloudprint

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	visible     = regexp.MustCompile(`^[!-~]+$`)
	control     = regexp.MustCompile(`[\x00-\x1f\x7f]`)
)

func canonical(id string) string {
	if !uuidPattern.MatchString(id) {
		return ""
	}
	return strings.ToLower(id)
}

func validText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && !control.MatchString(s) && utf8.RuneCountInString(s) <= limit
}

func validKey(key string, limit int) bool { return len(key) <= limit && visible.MatchString(key) }

func validFilename(s string) bool {
	return len(s) <= 255 && validText(s, 255) && s != "." && s != ".." && !strings.ContainsAny(s, `/\`)
}

func parseURL(raw string, local bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "# \\") || strings.Contains(u.Host, "*") || !utf8.ValidString(raw) {
		return nil, invalid("invalid URL")
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if local && u.Scheme == "http" {
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return u, nil
		}
	}
	return nil, invalid("expected an HTTPS URL")
}
