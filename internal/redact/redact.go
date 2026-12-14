// Package redact hides API keys, tokens, passwords, and private keys in text
// before it reaches a model.
package redact

import (
	"fmt"
	"regexp"
	"strings"
)

// placeholderPrefix starts every replacement Secrets makes.
const placeholderPrefix = "[REDACTED:"

// WriteBackError is what file-writing tools tell the model when it tries to
// save a placeholder in place of the secret it stands for.
const WriteBackError = "The new content contains a " + placeholderPrefix + "<kind>] placeholder. " +
	"Crush hid that secret from you; the file still holds the real value. " +
	"Edit around the secret instead of rewriting it, or ask the user to change it."

type rule struct {
	kind string
	re   *regexp.Regexp
	// valid, when set, must accept the match at loc in s for it to be hidden.
	valid func(s string, loc []int) bool
}

// pemBody matches what may sit between PEM armor lines, including view line
// numbers ("  12|") and JSON "\n" escapes, but not code or prose
// punctuation, so a lone BEGIN line in source hides little.
const pemBody = `[A-Za-z0-9+/=\s|:,.\\-]`

// The secret is a rule's last capture group, or the whole match when the
// rule has none. Rules run in order, so specific formats go before the
// generic ones and claim their match first.
var rules = []rule{
	{kind: "private-key", re: regexp.MustCompile(`-----BEGIN[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:` + pemBody + `*?-----END[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|(?:(?:\s|\\n)*(?:\d+\|)?[A-Za-z0-9+/=]{16,})+)`)},
	// The end of a key whose BEGIN line was cut off, as by a view offset.
	{kind: "private-key", re: regexp.MustCompile(`(?:[ \t]*(?:\d+\|)?[A-Za-z0-9+/=]{16,}\r?\n)+[ \t]*(?:\d+\|)?-----END[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)},
	{kind: "anthropic-key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{kind: "api-key", re: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{kind: "aws-access-key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9])[A-Z0-9]{16}\b`)},
	{kind: "github-token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,255}|github_pat_[A-Za-z0-9_]{22,255})\b`)},
	{kind: "gitlab-token", re: regexp.MustCompile(`\bgl(?:pat|dt|ptt|rt)-[A-Za-z0-9_-]{20,}`)},
	{kind: "slack-token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{kind: "slack-webhook", re: regexp.MustCompile(`https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_-]+`)},
	{kind: "google-api-key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{kind: "google-oauth-secret", re: regexp.MustCompile(`\bGOCSPX-[A-Za-z0-9_-]{28}`)},
	{kind: "stripe-key", re: regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`)},
	{kind: "huggingface-token", re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}`)},
	{kind: "npm-token", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{kind: "pypi-token", re: regexp.MustCompile(`\bpypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{50,}`)},
	{kind: "sendgrid-key", re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}`)},
	{kind: "digitalocean-token", re: regexp.MustCompile(`\bdo[por]_v1_[a-f0-9]{64}\b`)},
	{kind: "groq-key", re: regexp.MustCompile(`\bgsk_[A-Za-z0-9]{40,}`)},
	{kind: "xai-key", re: regexp.MustCompile(`\bxai-[A-Za-z0-9]{40,}`)},
	{kind: "replicate-token", re: regexp.MustCompile(`\br8_[A-Za-z0-9]{30,}`)},
	{kind: "shopify-token", re: regexp.MustCompile(`\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}\b`)},
	{kind: "linear-key", re: regexp.MustCompile(`\blin_api_[A-Za-z0-9]{40}\b`)},
	{kind: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	// Greedy up to the last "@" before the path, for unencoded "@"s, but
	// never past a quote, so it stays inside one string.
	{kind: "url-password", re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*:([^\s/?#"'<>` + "`" + `]+)@`)},
	{kind: "bearer-token", re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/-]{16,}=*)`)},
	{kind: "basic-auth", re: regexp.MustCompile(`(?i)\bauthorization:\s*basic\s+([A-Za-z0-9+/]{8,}={0,2})`)},
	{kind: "docker-auth", re: regexp.MustCompile(`\\?"auth\\?"\s*:\s*\\?"([A-Za-z0-9+/=]{8,})`)},
	{kind: "netrc-password", re: regexp.MustCompile(`(?i)\blogin\s+\S+\s+password\s+(\S+)`)},
	{
		kind: "secret",
		re: regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:api[_.-]?key|secret|token|passw(?:or)?d|access[_.-]?key|private[_.-]?key|account[_.-]?key|app[_.-]?key|client-key-data|credentials?)[A-Za-z0-9_.-]*)` +
			`(?:\\?["']?\s*(?::=|=>|[:=])|\\?["']\s*,)\s*\\?["']?` +
			"([^\\s\"'`\\\\()\\[\\]{}<>,]{8,})"),
		valid: literalSecret,
	},
}

var dottedName = regexp.MustCompile(`^[A-Za-z_]\w*(?:\??\.[A-Za-z_]\w*)+!?;?$`)

// literalSecret tells a literal secret in a generic assignment from code
// that only names one, as in "token := cfg.Token" or "tokens: count(x)".
func literalSecret(s string, loc []int) bool {
	key := strings.ToLower(s[loc[2]:loc[3]])
	value := s[loc[4]:loc[5]]
	if strings.Contains(key, "tokens") || strings.Contains(key, "tokeniz") {
		return false
	}
	if loc[5] < len(s) && (s[loc[5]] == '(' || s[loc[5]] == '[') {
		return false
	}
	if value[0] == '$' || strings.Contains(value, "://") || dottedName.MatchString(value) {
		return false
	}
	letter := strings.ContainsFunc(value, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
	other := strings.ContainsAny(value, "0123456789!@#$%^&*?;~+=")
	return letter && other
}

// Secrets replaces every secret in s with a [REDACTED:<kind>] placeholder
// and, when it hid any, puts a note telling the model so in front, where
// truncation cannot drop it.
func Secrets(s string) string {
	s, n := Hide(s)
	if n == 0 {
		return s
	}
	return fmt.Sprintf("[Crush hid %d secret(s) in this output and replaced each with a %s<kind>] placeholder. "+
		"The real values are unchanged on disk and in the environment. Do not ask for them, and never write the placeholders back into files.]\n\n", n, placeholderPrefix) + s
}

// Hide is Secrets without the note, returning how many secrets it hid.
func Hide(s string) (string, int) {
	n := 0
	for _, r := range rules {
		s = r.replace(s, &n)
	}
	return s, n
}

// AddsPlaceholder reports whether after holds a redaction placeholder that
// before did not, as when a model writes back output it only saw redacted.
func AddsPlaceholder(before, after string) bool {
	return strings.Contains(after, placeholderPrefix) && !strings.Contains(before, placeholderPrefix)
}

func (r rule) replace(s string, n *int) string {
	var b strings.Builder
	last := 0
	for pos := 0; pos < len(s); {
		loc := r.re.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		for i := range loc {
			if loc[i] >= 0 {
				loc[i] += pos
			}
		}
		start, end := loc[len(loc)-2], loc[len(loc)-1]
		if start < 0 || strings.HasPrefix(s[start:end], placeholderPrefix) || (r.valid != nil && !r.valid(s, loc)) {
			// A rejected value may itself hold an assignment, as in
			// "max_tokens=1;api_key=...", so look again from its start.
			pos = loc[1]
			if start > loc[0] {
				pos = start
			}
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(placeholderPrefix + r.kind + "]")
		last, pos = end, loc[1]
		*n++
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}
