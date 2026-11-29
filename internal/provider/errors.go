package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// OneLine reduces an HTTP error response to a single readable line.
func OneLine(code int, body []byte) string {
	if code == 530 {
		return "Cloudflare tunnel error (530): server unreachable"
	}
	prefix := fmt.Sprintf("HTTP %d: ", code)
	s := strings.TrimSpace(string(body))
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "<!doctype html") || strings.HasPrefix(low, "<html") || strings.Contains(low, "<html") {
		if m := titleRe.FindStringSubmatch(s); m != nil {
			if t := strings.Join(strings.Fields(m[1]), " "); t != "" {
				return prefix + t
			}
		}
		return prefix + "HTML error page"
	}
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return prefix + strings.Join(strings.Fields(e.Error.Message), " ")
	}
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200])
	}
	return prefix + line
}
