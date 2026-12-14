// Package redact hides API keys, tokens, passwords, and private keys in text
// before it reaches a model.
package redact

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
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

// The secret is a rule's last capture group that matched, or the whole
// match when none did. Rules run in order, so specific formats go before the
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
	{kind: "slack-webhook", re: regexp.MustCompile(`(?:^|\b)https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_-]+`)},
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
		re: regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:api[_.-]?key|secret|token|passw(?:or)?d|passphrase|[_.-]pass\b|access[_.-]?key|private[_.-]?key|account[_.-]?key|app[_.-]?key|client-key-data|credentials?)[A-Za-z0-9_.-]*)` +
			`(?:\\?["']?[ \t]*(?::=|=>|[:=])|\\?["'][ \t]*,)[ \t]*` +
			`(?:\\?"([^"\\\n]{8,})\\?"|'([^'\\\n]{8,})'|\\?["']?` + "([^\\s\"'`\\\\()\\[\\]{}<>,]{8,}))"),
		valid: literalSecret,
	},
}

var (
	dottedName = regexp.MustCompile(`^[&*]?[A-Za-z_]\w*(?:\??\.[A-Za-z_]\w*)+!?;?$`)
	// nameWords, as whole parts of a value, mark it as naming a secret, or
	// as a keyword, rather than being one, as in "secretName: my-secret"
	// or "credentials: same-origin".
	nameWords = []string{
		"secret", "secrets", "token", "tokens", "password", "passwords", "passwd", "pass", "key", "keys",
		"auth", "authorization", "bearer", "header", "credential", "credentials", "name", "origin", "undefined", "required", "optional",
	}
	// refWords, as the last part of a key, mark its value as pointing at a
	// secret rather than holding one, as in "passwordFile: /etc/pw" or
	// "SECRET_BACKEND=vault".
	refWords = []string{
		"name", "names", "file", "path", "dir", "ref", "env", "backend", "type", "provider", "store",
		"mode", "kind", "length", "size", "count", "header", "field", "version",
	}
	wordParts = regexp.MustCompile(`[A-Z][a-z]+|[a-z]+|[A-Z]+`)
	letters   = regexp.MustCompile(`^[A-Za-z]+$`)
	// proseWords mark a quoted value with spaces as a message, not a
	// passphrase, as in password: "must be at least 8 characters".
	proseWords = regexp.MustCompile(`(?i)\b(?:the|a|an|is|are|be|must|should|at|of|to|for|not|and|or|your|please|enter|invalid)\b|[.?!:]$`)
)

// literalSecret tells a literal secret in a generic assignment from code
// that only names one, as in "token := cfg.Token" or "tokens: count(x)".
func literalSecret(s string, loc []int) bool {
	key := strings.ToLower(s[loc[2]:loc[3]])
	keyWords := wordParts.FindAllString(s[loc[2]:loc[3]], -1)
	if len(keyWords) > 0 && (slices.Contains(refWords, strings.ToLower(keyWords[len(keyWords)-1])) || strings.EqualFold(keyWords[0], "existing")) {
		return false
	}
	quoted := loc[4] >= 0 || loc[6] >= 0
	start, end := secretBounds(loc)
	value := s[start:end]
	if strings.Contains(key, "tokens") || strings.Contains(key, "tokeniz") {
		return false
	}
	if !quoted && end < len(s) && (s[end] == '(' || s[end] == '[') {
		return false
	}
	if value[0] == '$' || value[0] == '&' || strings.Contains(value, "://") || dottedName.MatchString(value) ||
		strings.Contains(value, "{{") || strings.Contains(value, "%s") || strings.Contains(value, "%v") {
		return false
	}
	if !strings.ContainsFunc(value, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) {
		return false
	}
	names := slices.ContainsFunc(wordParts.FindAllString(value, -1), func(w string) bool {
		return slices.Contains(nameWords, strings.ToLower(w))
	})
	strong := strings.ContainsAny(value, "0123456789!@#$%^&*?;~+=")
	// Between the key and the value, without the value's opening quote.
	sep := strings.TrimRight(s[loc[3]:start], `"'\`)
	if strings.Contains(sep, ",") {
		// A "KEY", "value" pair, which lists of plain strings resemble.
		return strong && !strings.ContainsAny(value, " \t")
	}
	if strings.ContainsAny(value, " \t") {
		// Only quoted values have spaces; tokens and keys never do.
		passwordKey := strings.Contains(key, "pass") || strings.Contains(key, "secret")
		return passwordKey && !names && !proseWords.MatchString(value)
	}
	if strong {
		return true
	}
	// A value of letters alone is taken as a literal when quoted, or when
	// written as in .env ("KEY=value") or YAML ("key: value") files, but
	// not as in code ("key = name") or when it names something.
	if names || !letters.MatchString(value) {
		return false
	}
	if quoted {
		return true
	}
	envStyle := sep == "="
	yamlStyle := strings.TrimSpace(sep) == ":" && strings.HasPrefix(sep, ":")
	return (envStyle || yamlStyle) && endsLine(s[end:])
}

// endsLine reports whether rest holds nothing before the end of its line
// but blanks or a comment.
func endsLine(rest string) bool {
	rest = strings.TrimLeft(rest, " \t")
	return rest == "" || rest[0] == '\n' || rest[0] == '\r' || rest[0] == '#'
}

// secretBounds returns where the secret sits in a match: its last capture
// group that matched, or the whole match when no group did.
func secretBounds(loc []int) (int, int) {
	for i := len(loc) - 2; i >= 2; i -= 2 {
		if loc[i] >= 0 {
			return loc[i], loc[i+1]
		}
	}
	return loc[0], loc[1]
}

type enabledKey struct{}

// WithEnabled returns a context under which secrets are hidden when
// enabled is true and left as they are when it is false, for users who
// turn redaction off. Without it, secrets are hidden.
func WithEnabled(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, enabledKey{}, enabled)
}

func enabled(ctx context.Context) bool {
	on, ok := ctx.Value(enabledKey{}).(bool)
	return on || !ok
}

// Secrets replaces every secret in s with a [REDACTED:<kind>] placeholder
// and, when it hid any, puts a note telling the model so in front, where
// truncation cannot drop it.
func Secrets(ctx context.Context, s string) string {
	if !enabled(ctx) {
		return s
	}
	s, n := hide(s)
	if n == 0 {
		return s
	}
	return fmt.Sprintf("[Crush hid %d secret(s) in this output and replaced each with a %s<kind>] placeholder. "+
		"The real values are unchanged on disk and in the environment. Do not ask for them, and never write the placeholders back into files.]\n\n", n, placeholderPrefix) + s
}

// Hide is Secrets without the note, for text shown only to the user.
func Hide(ctx context.Context, s string) string {
	if !enabled(ctx) {
		return s
	}
	s, _ = hide(s)
	return s
}

// JSON hides secrets in every string of the JSON document s, as kept in
// tool metadata, and keeps it valid JSON.
func JSON(ctx context.Context, s string) string {
	if s == "" || !enabled(ctx) {
		return s
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		out, _ := hide(s)
		return out
	}
	n := 0
	v = hideIn(v, &n)
	if n == 0 {
		return s
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		out, _ := hide(s)
		return out
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func hideIn(v any, n *int) any {
	switch v := v.(type) {
	case string:
		out, k := hide(v)
		*n += k
		return out
	case []any:
		for i := range v {
			v[i] = hideIn(v[i], n)
		}
	case map[string]any:
		for k, x := range v {
			v[k] = hideIn(x, n)
		}
	}
	return v
}

func hide(s string) (string, int) {
	n := 0
	for _, r := range rules {
		s = r.replace(s, &n)
	}
	return s, n
}

// AddsPlaceholder reports whether after holds a redaction placeholder that
// before did not, as when a model writes back output it only saw redacted.
func AddsPlaceholder(ctx context.Context, before, after string) bool {
	return enabled(ctx) && strings.Contains(after, placeholderPrefix) && !strings.Contains(before, placeholderPrefix)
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
		start, end := secretBounds(loc)
		if strings.HasPrefix(s[start:end], placeholderPrefix) || (r.valid != nil && !r.valid(s, loc)) {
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
