// Package sanitize redacts credential, endpoint, bucket, account, and
// signed-URL material from strings so they are safe to print or log.
package sanitize

import (
	"regexp"
	"strings"

	"r2-sync/internal/config"
)

var (
	urlRe = regexp.MustCompile("https?://[^ \t\r\n\"]+")
	sigRe = regexp.MustCompile("(?i)(X-Amz-Signature|X-Amz-Credential|Signature)=[^&\\s\"]+")
)

// String removes credential values, endpoint/bucket/account strings, and
// signed-URL material from s, then strips terminal control runes. cfg may
// be nil, in which case only signature parameters, URLs, and control
// runes are removed.
func String(s string, cfg *config.Config) string {
	if cfg != nil {
		for _, v := range []string{cfg.SecretAccessKey, cfg.AccessKeyID, cfg.AccountID, cfg.BucketName, cfg.Endpoint(), strings.TrimPrefix(cfg.Endpoint(), "https://")} {
			if v != "" {
				s = strings.ReplaceAll(s, v, "<redacted>")
			}
		}
	}
	s = sigRe.ReplaceAllString(s, "$1=<redacted>")
	s = urlRe.ReplaceAllString(s, "<redacted-url>")
	return stripTerminalControl(s)
}

// isStrippedRune reports whether r must never reach a terminal or a log
// line: C0/C1/DEL controls and bidi/format spoofers.
func isStrippedRune(r rune) bool {
	switch {
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0xfeff:
		return true
	}
	return false
}

func stripTerminalControl(s string) string {
	if !strings.ContainsFunc(s, isStrippedRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isStrippedRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
