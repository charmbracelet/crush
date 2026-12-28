// Package redact hides API keys, tokens, passwords, and private keys in text
// before it reaches a model.
package redact

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// placeholderPrefix starts every replacement Secrets makes.
const placeholderPrefix = "[REDACTED:"

// placeholder matches a replacement Secrets made: the kind of secret, and
// an ID that stands for its value, so a placeholder the model copies into
// an edit can be turned back into the secret.
var placeholder = regexp.MustCompile(`\[REDACTED:[a-z-]+#([0-9a-f]{6})\]`)

// ErrUnknownPlaceholder is what file-writing tools tell the model when it
// writes a placeholder that stands for no secret in the file.
var ErrUnknownPlaceholder = errors.New("the new content contains a " + placeholderPrefix + "<kind>#<id>] placeholder " +
	"that matches no secret in the file as it is now, so Crush cannot put the real value back. " +
	"View the file again for its current placeholders, which change when Crush restarts, " +
	"and use each only where the file holds that secret")

// ErrExposed is what file-writing tools tell the model when a change would
// leave one of the file's secrets where Crush no longer recognizes it, and
// so would show it to the model the next time the file is read.
var ErrExposed = errors.New("this change would leave a secret where Crush can no longer hide it, " +
	"such as under a name that does not look secret, so it would be shown in plain text. " +
	"Keep each secret under a name like *_KEY, *_TOKEN, *_SECRET, or *_PASSWORD, or ask the user to make this change")

// idKey keys the placeholder IDs. It lives only as long as the process, so
// an ID reveals nothing about a secret but whether two are the same.
var idKey = func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}()

type rule struct {
	kind string
	re   *regexp.Regexp
	// needles are strings that every match holds, so text without any of
	// them is skipped without running re, which is slow on large output.
	// With fold, they are lowercase and searched for ignoring ASCII case.
	needles []string
	// search is what is searched for: needles, plus foldRunes with fold.
	search []string
	fold   bool
	// window finds, around each line holding needles, the text that every
	// match through them lies in, so re, which is slow on large text, runs
	// only there.
	window window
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
	{kind: "private-key", needles: []string{"PRIVATE KEY"}, window: pemBlock{}, re: regexp.MustCompile(`-----BEGIN[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:` + pemBody + `*?-----END[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|(?:(?:\s|\\n)*(?:\d+\|)?[A-Za-z0-9+/=]{16,})+)`)},
	// The end of a key whose BEGIN line was cut off, as by a view offset.
	{kind: "private-key", needles: []string{"PRIVATE KEY"}, window: pemTail{}, re: regexp.MustCompile(`(?:[ \t]*(?:\d+\|)?[A-Za-z0-9+/=]{16,}\r?\n)+[ \t]*(?:\d+\|)?-----END[A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)},
	{kind: "anthropic-key", needles: []string{"sk-ant-"}, window: line{}, re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{kind: "api-key", needles: []string{"sk-"}, window: line{}, re: regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{kind: "aws-access-key", needles: []string{"AKIA", "ASIA", "ABIA", "ACCA", "A3T"}, window: line{}, re: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA|A3T[A-Z0-9])[A-Z0-9]{16}\b`)},
	{kind: "github-token", needles: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"}, window: line{}, re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,255}|github_pat_[A-Za-z0-9_]{22,255})\b`)},
	{kind: "gitlab-token", needles: []string{"glpat-", "gldt-", "glptt-", "glrt-"}, window: line{}, re: regexp.MustCompile(`\bgl(?:pat|dt|ptt|rt)-[A-Za-z0-9_-]{20,}`)},
	{kind: "slack-token", needles: []string{"xox"}, window: line{}, re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{kind: "slack-webhook", needles: []string{"hooks.slack.com"}, window: line{}, re: regexp.MustCompile(`(?:^|\b)https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_-]+`)},
	{kind: "google-api-key", needles: []string{"AIza"}, window: line{}, re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{kind: "google-oauth-secret", needles: []string{"GOCSPX-"}, window: line{}, re: regexp.MustCompile(`\bGOCSPX-[A-Za-z0-9_-]{28}`)},
	{kind: "stripe-key", needles: []string{"_live_", "_test_"}, window: line{}, re: regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`)},
	{kind: "huggingface-token", needles: []string{"hf_"}, window: line{}, re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}`)},
	{kind: "npm-token", needles: []string{"npm_"}, window: line{}, re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{kind: "pypi-token", needles: []string{"pypi-"}, window: line{}, re: regexp.MustCompile(`\bpypi-AgEIcHlwaS5vcmc[A-Za-z0-9_-]{50,}`)},
	{kind: "sendgrid-key", needles: []string{"SG."}, window: line{}, re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}`)},
	{kind: "digitalocean-token", needles: []string{"_v1_"}, window: line{}, re: regexp.MustCompile(`\bdo[por]_v1_[a-f0-9]{64}\b`)},
	{kind: "groq-key", needles: []string{"gsk_"}, window: line{}, re: regexp.MustCompile(`\bgsk_[A-Za-z0-9]{40,}`)},
	{kind: "xai-key", needles: []string{"xai-"}, window: line{}, re: regexp.MustCompile(`\bxai-[A-Za-z0-9]{40,}`)},
	{kind: "replicate-token", needles: []string{"r8_"}, window: line{}, re: regexp.MustCompile(`\br8_[A-Za-z0-9]{30,}`)},
	{kind: "shopify-token", needles: []string{"shp"}, window: line{}, re: regexp.MustCompile(`\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}\b`)},
	{kind: "linear-key", needles: []string{"lin_api_"}, window: line{}, re: regexp.MustCompile(`\blin_api_[A-Za-z0-9]{40}\b`)},
	{kind: "jwt", needles: []string{"eyJ"}, window: line{}, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	// Greedy up to the last "@" before the path, for unencoded "@"s, but
	// never past a quote, so it stays inside one string.
	{kind: "url-password", needles: []string{"://"}, window: line{}, valid: exampleURL, re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*:([^\s/?#"'<>` + "`" + `]+)@`)},
	{kind: "bearer-token", needles: []string{"bearer"}, fold: true, window: spaced{0, 1, blank}, re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/-]{16,}=*)`)},
	{kind: "basic-auth", needles: []string{"basic"}, fold: true, window: spaced{1, 1, blank}, re: regexp.MustCompile(`(?i)\bauthorization:\s*basic\s+([A-Za-z0-9+/]{8,}={0,2})`)},
	{kind: "docker-auth", needles: []string{"auth"}, window: spaced{0, 2, blank}, re: regexp.MustCompile(`\\?"auth\\?"\s*:\s*\\?"([A-Za-z0-9+/=]{8,})`)},
	// View's line numbers may sit between the words of a multi-line entry.
	{kind: "netrc-password", needles: []string{"password"}, fold: true, window: spaced{2, 1, blank + "0123456789|"}, re: regexp.MustCompile(`(?i)\blogin(?:\s|\d+\|)+\S+(?:\s|\d+\|)+password(?:\s|\d+\|)+(\S+)`)},
	{
		kind:    "secret",
		needles: []string{"key", "secret", "token", "pass", "credential"},
		fold:    true,
		window:  line{},
		re: regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:api[_.-]?key|secret|token|passw(?:or)?d|passphrase|[_.-]pass\b|access[_.-]?key|private[_.-]?key|account[_.-]?key|app[_.-]?key|client-key-data|credentials?)[A-Za-z0-9_.-]*)` +
			`(?:\\?["']?[ \t]*(?::=|=>|[:=])|\\?["'][ \t]*,)[ \t]*` +
			`(?:\\?"([^"\\\n]{8,})\\?"|'([^'\\\n]{8,})'|\\?["']?` + "([^\\s\"'`\\\\()\\[\\]{}<>,]{8,}))"),
		valid: literalSecret,
	},
}

// lineNumbers matches a line break with the indent and any line number
// view puts after it.
var lineNumbers = regexp.MustCompile(`\r?\n[ \t]*(?:\d+\|)?[ \t]*`)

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
	// The key sits inside a string literal the value's quote closes, so the
	// "value" is the code between two literals, as in "TOKEN="+token+"\n".
	if quoted && loc[2] > 0 && s[loc[2]-1] == '"' && !strings.ContainsAny(s[loc[3]:start-1], `"'`) {
		return false
	}
	if stockPlaceholder(value) {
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
	if pathURL(key, value) || !quoted && (grepLocation(s, loc, key, value, sep) || selfNamed(s, loc, value, sep) || branchLabel(s, loc, value)) {
		return false
	}
	if strings.Contains(sep, ",") {
		// A "KEY", "value" pair, which lists of plain strings resemble,
		// unless the key ends a path in a format string, as in
		// Sprintf("%s/token", endpoint).
		return strong && !strings.ContainsAny(value, " \t") && (loc[2] == 0 || s[loc[2]-1] != '/')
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

// Secrets replaces every secret in s with a [REDACTED:<kind>#<id>]
// placeholder and, when s then holds any, puts a note telling the model so
// in front, where truncation cannot drop it.
func Secrets(ctx context.Context, s string) string {
	return Note(ctx, Hide(ctx, s))
}

// Added is Secrets for what after has that before does not, which is all from
// the first difference to the last. What they share around that stays, as
// whoever wrote it chose to send it. Words count as a whole, since a secret
// can start like the text in whose place it is.
func Added(ctx context.Context, before, after string) string {
	const blanks = " \t\r\n"
	start, suf := commonEnds(before, after)
	end := len(after) - suf
	if start == end {
		return after
	}
	if !strings.Contains(blanks, after[start:start+1]) {
		start = strings.LastIndexAny(after[:start], blanks) + 1
	}
	if !strings.Contains(blanks, after[end-1:end]) {
		if i := strings.IndexAny(after[end:], blanks); i >= 0 {
			end += i
		} else {
			end = len(after)
		}
	}
	return after[:start] + Secrets(ctx, after[start:end]) + after[end:]
}

// Hide is Secrets without the note, for text shown only to the user.
func Hide(ctx context.Context, s string) string {
	if !enabled(ctx) {
		return s
	}
	s, _ = hide(s)
	return s
}

// Note puts the note Secrets adds in front of s when s holds placeholders,
// for text whose secrets were hidden piece by piece.
func Note(ctx context.Context, s string) string {
	if !enabled(ctx) || strings.HasPrefix(s, notePrefix) {
		return s
	}
	n := len(placeholder.FindAllStringIndex(s, -1))
	if n == 0 {
		return s
	}
	return fmt.Sprintf(notePrefix+"%d secret(s) in this output and replaced each with a %s<kind>#<id>] placeholder. "+
		"The real values are unchanged on disk and in the environment; do not ask for them. "+
		"To edit text around a secret, copy its placeholder exactly and Crush writes the real value back.]\n\n", n, placeholderPrefix) + s
}

const notePrefix = "[Crush hid "

// StripNote removes the note Note puts in front of s, for showing the user
// a tool result the model saw.
func StripNote(s string) string {
	if !strings.HasPrefix(s, notePrefix) {
		return s
	}
	if _, rest, ok := strings.Cut(s, "]\n\n"); ok {
		return rest
	}
	return s
}

// windowSlack is how much more than asked Window hides, so the window still
// covers the limit once placeholders shorter than their secrets pull the
// text after them in. Windows end on line breaks: no secret but a private
// key spans lines, and those rules cope with a cut key.
const windowSlack = 64 << 10

// Window hides the secrets in the first and last limit bytes of s, which is
// all a head-and-tail truncation to limit bytes keeps, and leaves the
// middle as it is. Hiding all of a large output is slow.
func Window(ctx context.Context, s string, limit int) string {
	if !enabled(ctx) {
		return s
	}
	n := WindowEndSize(limit)
	if len(s) <= 2*n {
		return Hide(ctx, s)
	}
	head, tail, ok := WindowEnds(ctx, s[:n], s[len(s)-n:], limit)
	if !ok {
		return Hide(ctx, s)
	}
	return head + s[n:len(s)-n] + tail
}

// WindowEndSize is how many bytes at each end of s Window hides secrets
// in. It hides all of an s up to twice that long.
func WindowEndSize(limit int) int { return limit + windowSlack }

// WindowEnds is Window for callers that never hold s whole. Given head and
// tail, the first and last WindowEndSize(limit) bytes of an s longer than
// twice that, Window(s) is h + s[len(head):len(s)-len(tail)] + t when ok,
// each of h and t then at least limit bytes long. It is not ok when Window
// hides s whole, which needs s whole, or when head or tail is the wrong
// length.
func WindowEnds(ctx context.Context, head, tail string, limit int) (h, t string, ok bool) {
	n := WindowEndSize(limit)
	if len(head) != n || len(tail) != n {
		return "", "", false
	}
	if !enabled(ctx) {
		return head, tail, true
	}
	headEnd := lineEnd(head, n)
	tailStart := lineStart(tail, 0)
	h, _ = hide(head[:headEnd])
	t, _ = hide(tail[tailStart:])
	// Placeholders shorter than their secrets pull raw text into the
	// window; hide it all rather than keep any.
	if len(h) < limit || len(t) < limit {
		return "", "", false
	}
	return h + head[headEnd:], tail[:tailStart] + t, true
}

// lineEnd returns the end of the last whole line before i, or i when the
// half window before it holds no line break.
func lineEnd(s string, i int) int {
	if j := strings.LastIndexByte(s[i-windowSlack/2:i], '\n'); j >= 0 {
		return i - windowSlack/2 + j + 1
	}
	// ponytail: a line longer than windowSlack/2 is cut raw, which could
	// split a secret only if one were that long.
	return i
}

// lineStart returns the start of the first whole line after i, or i when
// the half window after it holds no line break.
func lineStart(s string, i int) int {
	if j := strings.IndexByte(s[i:i+windowSlack/2], '\n'); j >= 0 {
		return i + j + 1
	}
	return i
}

// Restore turns each placeholder in text back into the secret it stands
// for in content, so an edit the model wrote against redacted output
// applies to the real file. It fails when text holds a placeholder for a
// secret content does not have.
func Restore(ctx context.Context, content, text string) (string, error) {
	return Restorer(ctx, content)(text)
}

// Restorer is Restore for many texts against the same content, which it
// scans for secrets once.
func Restorer(ctx context.Context, content string) func(text string) (string, error) {
	var originals map[string]string
	return func(text string) (string, error) {
		if !enabled(ctx) || !placeholder.MatchString(text) {
			return text, nil
		}
		if originals == nil {
			_, originals = hide(content)
		}
		var missing bool
		out := placeholder.ReplaceAllStringFunc(text, func(p string) string {
			if v := originals[placeholder.FindStringSubmatch(p)[1]]; v != "" {
				return v
			}
			// A placeholder written in the file itself, as in docs or
			// logs, is plain text.
			if !strings.Contains(content, p) {
				missing = true
			}
			return p
		})
		if missing {
			return "", ErrUnknownPlaceholder
		}
		return out, nil
	}
}

// Exposes reports, with ErrExposed, when after holds one of before's
// secrets in more places where redaction does not hide it than before
// does, as when an edit renames DB_PASSWORD to DB_PW.
func Exposes(ctx context.Context, before, after string) error {
	if !enabled(ctx) {
		return nil
	}
	// Any of before's secrets may have been put back anywhere in after, so
	// all of before is searched; after reuses what was found in every
	// window it did not change.
	m := memo{}
	hiddenBefore, originals := m.hide(before)
	if len(originals) == 0 {
		return nil
	}
	hiddenAfter, _ := m.hide(after)
	// Every copy of a secret that the two texts do not share overlaps where
	// they differ, so only that span, widened by the secret's length less
	// one, is counted, which is far faster than counting all of a large
	// file for each secret.
	pre, suf := commonEnds(hiddenBefore, hiddenAfter)
	for _, v := range originals {
		if v == "" {
			continue
		}
		margin := len(v) - 1
		b := hiddenBefore[max(0, pre-margin):min(len(hiddenBefore), len(hiddenBefore)-suf+margin)]
		a := hiddenAfter[max(0, pre-margin):min(len(hiddenAfter), len(hiddenAfter)-suf+margin)]
		if countAll(a, v) > countAll(b, v) {
			return ErrExposed
		}
	}
	return nil
}

// countAll counts the copies of v in s, overlapping ones too. A count that
// skips overlaps depends on where it starts, so it differs between a span
// and the whole text.
func countAll(s, v string) int {
	n := 0
	for i := 0; ; {
		j := strings.Index(s[i:], v)
		if j < 0 {
			return n
		}
		n++
		i += j + 1
	}
}

// commonEnds returns how many bytes a and b share at their start and, past
// those, at their end.
func commonEnds(a, b string) (pre, suf int) {
	n := min(len(a), len(b))
	// Chunks compare far faster than bytes.
	for chunk := 4096; pre < n; {
		k := min(chunk, n-pre)
		if a[pre:pre+k] != b[pre:pre+k] {
			if chunk == 1 {
				break
			}
			chunk /= 16
			continue
		}
		pre += k
	}
	for chunk := 4096; suf < n-pre; {
		k := min(chunk, n-pre-suf)
		if a[len(a)-suf-k:len(a)-suf] != b[len(b)-suf-k:len(b)-suf] {
			if chunk == 1 {
				break
			}
			chunk /= 16
			continue
		}
		suf += k
	}
	return pre, suf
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
	changed := false
	v = hideIn(v, &changed)
	if !changed {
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

func hideIn(v any, changed *bool) any {
	switch v := v.(type) {
	case string:
		out, _ := hide(v)
		*changed = *changed || out != v
		return out
	case []any:
		for i := range v {
			v[i] = hideIn(v[i], changed)
		}
	case map[string]any:
		for k, x := range v {
			v[k] = hideIn(x, changed)
		}
	}
	return v
}

// hide replaces the secrets in s with placeholders and returns the secret
// each placeholder ID stands for; an ID two secrets share maps to "".
func hide(s string) (string, map[string]string) {
	return memo(nil).hide(s)
}

// memo keeps what each rule made of each window, so hiding text much like
// text hidden before searches only the windows that changed.
type memo map[memoKey]memoEntry

type memoKey struct {
	rule   int
	window string
}

type memoEntry struct {
	out       string
	originals map[string]string
}

// hide hides secrets as the package-level hide does, reusing and adding to
// m when it is not nil.
func (m memo) hide(s string) (string, map[string]string) {
	originals := map[string]string{}
	var lower string
	for ri, r := range rules {
		hay := s
		if r.fold {
			if lower == "" {
				lower = asciiLower(s)
			}
			hay = lower
		}
		if next := r.replaceWindows(s, hay, originals, m, ri); next != s {
			s, lower = next, ""
		}
	}
	return s, originals
}

// asciiLower lowercases ASCII letters only, keeping every byte where it is.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// foldRunes are the runes that (?i) matches as ASCII letters: U+017F (ſ)
// as s and U+212A (Kelvin sign) as k. asciiLower leaves them as they are,
// so rules that fold case search for them as needles too.
var foldRunes = []string{"\u017f", "\u212a"}

func init() {
	for i, r := range rules {
		rules[i].search = r.needles
		if r.fold {
			rules[i].search = slices.Concat(r.needles, foldRunes)
		}
	}
}

// replaceWindows runs replace on each window around the needles in hay,
// which is s as the needles are searched in. Windows that overlap are
// joined, so no match is split between two. With m, what rule ri made of
// a window is reused.
func (r rule) replaceWindows(s, hay string, originals map[string]string, m memo, ri int) string {
	var hits []int
	for _, n := range r.search {
		for i := 0; ; {
			j := strings.Index(hay[i:], n)
			if j < 0 {
				break
			}
			hits = append(hits, i+j)
			i += j + len(n)
		}
	}
	if len(hits) == 0 {
		return s
	}
	slices.Sort(hits)
	var windows [][2]int
	around := r.window.pass(s)
	start := 0
	for k := 0; k < len(hits); {
		h := hits[k]
		if j := strings.LastIndexByte(s[start:h], '\n'); j >= 0 {
			start += j + 1
		}
		l := needleLine{start: start, end: len(s), last: h}
		if j := strings.IndexByte(s[h:], '\n'); j >= 0 {
			l.end = h + j
		}
		for ; k < len(hits) && hits[k] < l.end; k++ {
			l.last = hits[k]
		}
		if a, b, ok := around(l); ok {
			windows = append(windows, [2]int{a, b})
		}
		start = l.end
	}
	slices.SortFunc(windows, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	last := 0
	for j := 0; j < len(windows); {
		w := windows[j]
		for j++; j < len(windows) && windows[j][0] <= w[1]; j++ {
			w[1] = max(w[1], windows[j][1])
		}
		if out := r.replaceMemo(s[w[0]:w[1]], originals, m, ri); out != s[w[0]:w[1]] {
			if last == 0 {
				b.Grow(len(s))
			}
			b.WriteString(s[last:w[0]])
			b.WriteString(out)
			last = w[1]
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// needleLine is a line holding needles, from start to end without its line
// break, whose last needle starts at last.
type needleLine struct{ start, end, last int }

// A window tells where in a text the matches through a rule's needles lie.
type window interface {
	// pass starts a pass over s and returns what is then called for each
	// line holding needles, in order: it gives the part of s that holds
	// every match a needle on l can be part of, or false when none can.
	pass(s string) func(l needleLine) (start, end int, ok bool)
}

// line is the window of rules that never match across lines.
type line struct{}

func (line) pass(string) func(needleLine) (int, int, bool) {
	return func(l needleLine) (int, int, bool) { return l.start, l.end, true }
}

// blank is what lines a match can cross between its words hold, as \s
// matches it.
const blank = " \t\r\f"

// spaced is the window of rules whose matches are a few words with only
// blank lines between, a line being blank when it holds nothing but
// blanks: from back lines that are not blank before the needle's line to
// fwd such lines after it.
type spaced struct {
	back, fwd int
	blanks    string
}

func (w spaced) pass(s string) func(needleLine) (int, int, bool) {
	return func(l needleLine) (int, int, bool) {
		start, end := l.start, l.end
		for n := w.back; n > 0 && start > 0; {
			above := strings.LastIndexByte(s[:start-1], '\n') + 1
			if strings.Trim(s[above:start-1], w.blanks) != "" {
				n--
			}
			start = above
		}
		for n := w.fwd; n > 0 && end < len(s); {
			below := len(s)
			if j := strings.IndexByte(s[end+1:], '\n'); j >= 0 {
				below = end + 1 + j
			}
			if strings.Trim(s[end+1:below], w.blanks) != "" {
				n--
			}
			end = below
		}
		return start, end, true
	}
}

// pemBytes are the bytes pemBody matches, which are all a private key match
// holds.
var pemBytes = func() (t [256]bool) {
	re := regexp.MustCompile(`^` + pemBody + `$`)
	for c := range t {
		t[c] = re.MatchString(string(rune(c)))
	}
	return t
}()

// pemBlock is the window of the rule for whole keys, which start at a BEGIN
// line and hold only pemBytes, so they end before the first other byte.
type pemBlock struct{}

func (pemBlock) pass(s string) func(needleLine) (int, int, bool) {
	// The end of the last run of pemBytes, which a later needle inside it
	// shares, so no run is scanned twice.
	runEnd := 0
	return func(l needleLine) (int, int, bool) {
		if !strings.Contains(s[l.start:l.end], "-----BEGIN") {
			return 0, 0, false
		}
		end := max(l.last, runEnd)
		for end < len(s) && pemBytes[s[end]] {
			end++
		}
		runEnd = end
		return l.start, end, true
	}
}

// pemLine is a whole line of key body, as the rule for cut-off keys matches
// it.
var pemLine = regexp.MustCompile(`^[ \t]*(?:\d+\|)?[A-Za-z0-9+/=]{16,}\r?$`)

// pemTail is the window of the rule for cut-off keys, which end at an END
// line after whole lines of key body and the end of the line before them.
type pemTail struct{}

func (pemTail) pass(s string) func(needleLine) (int, int, bool) {
	return func(l needleLine) (int, int, bool) {
		if !strings.Contains(s[l.start:l.end], "-----END") {
			return 0, 0, false
		}
		start := l.start
		for start > 0 {
			above := strings.LastIndexByte(s[:start-1], '\n') + 1
			body := pemLine.MatchString(s[above : start-1])
			start = above
			if !body {
				break
			}
		}
		return start, l.end, true
	}
}

// replaceMemo is replace, reusing what rule ri made of the same window
// before. Only a window without placeholders is kept: replace reads
// originals for those, so it gives the same for the same window only
// without them.
func (r rule) replaceMemo(s string, originals map[string]string, m memo, ri int) string {
	if m == nil || strings.Contains(s, placeholderPrefix) {
		return r.replace(s, originals)
	}
	key := memoKey{ri, s}
	e, ok := m[key]
	if !ok {
		e.originals = map[string]string{}
		e.out = r.replace(s, e.originals)
		m[key] = e
	}
	for id, v := range e.originals {
		record(originals, id, v)
	}
	return e.out
}

func (r rule) replace(s string, originals map[string]string) string {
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
		b.WriteString(r.placeholder(s[start:end], originals))
		last, pos = end, loc[1]
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// placeholder returns what secret is replaced with and records the value
// it stands for. A secret may hold the placeholder of one hidden by an
// earlier rule, which is put back first.
func (r rule) placeholder(secret string, originals map[string]string) string {
	secret = placeholder.ReplaceAllStringFunc(secret, func(p string) string {
		if v := originals[placeholder.FindStringSubmatch(p)[1]]; v != "" {
			return v
		}
		return p
	})
	mac := hmac.New(sha256.New, idKey)
	// View puts line numbers in a multi-line key; the file has none.
	mac.Write([]byte(lineNumbers.ReplaceAllString(secret, "\n")))
	id := hex.EncodeToString(mac.Sum(nil)[:3])
	record(originals, id, secret)
	return placeholderPrefix + r.kind + "#" + id + "]"
}

// record notes that id stands for secret, or for no one secret when another
// already has it.
func record(originals map[string]string, id, secret string) {
	if v, ok := originals[id]; ok && v != secret {
		originals[id] = ""
	} else {
		originals[id] = secret
	}
}

// stockWords are values documentation writes where a secret would go.
var stockWords = []string{"password", "passwd", "pass", "pwd", "secret", "token"}

// stockPlaceholder reports whether secret is one documentation and examples
// use in place of a real one: a word like "password", a run of one
// character, or one of AWS's published example keys, which end in EXAMPLE.
func stockPlaceholder(secret string) bool {
	if slices.Contains(stockWords, strings.ToLower(secret)) || strings.HasSuffix(secret, "EXAMPLE") || strings.HasSuffix(secret, "EXAMPLEKEY") {
		return true
	}
	return len(secret) >= 4 && strings.Count(secret, secret[:1]) == len(secret)
}

var (
	// sourceExt is a short file extension that is not a secret's key word.
	sourceExt = regexp.MustCompile(`\.(?:[a-z]{1,4})$`)
	lineNum   = regexp.MustCompile(`^\d+[:-]`)
	arnPrefix = regexp.MustCompile(`\barn:aws[a-z-]*:(?:[^\s:]*:)*$`)
	ident     = regexp.MustCompile(`^[A-Za-z_]\w*$`)
	// exampleHost is a host reserved for documentation (RFC 2606).
	// logField is a field set to a whole number or a boolean.
	logField    = regexp.MustCompile(`^[a-z][a-z0-9_]*=(?:\d+|true|false)$`)
	exampleHost = regexp.MustCompile(`^(?:[\w-]+\.)*example\.(?:com|org|net)(?:[:/?#]|$)`)
)

// grepLocation reports whether a bare-colon match is grep's file:line:
// prefix, as in "token.go:12:func", or part of an ARN.
func grepLocation(s string, loc []int, key, value, sep string) bool {
	if sep != ":" {
		return false
	}
	ext := sourceExt.FindString(key)
	file := ext != "" && ext != ".key" && ext != ".pass" && ext != ".pwd"
	return file && lineNum.MatchString(value) || arnPrefix.MatchString(s[:loc[2]])
}

// branchLabel reports whether the key ends a path, as in a branch name
// labelling a log field: "feat/managed-credentials: conflicts=1".
func branchLabel(s string, loc []int, value string) bool {
	return loc[2] > 0 && s[loc[2]-1] == '/' && logField.MatchString(value)
}

// selfNamed reports whether value repeats the end of its key, so it names
// what it holds, as in "c.exchangeTokenRequest = exchangeTokenRequest".
func selfNamed(s string, loc []int, value, sep string) bool {
	named := strings.TrimRight(value, ".;,")
	return sep != "=" && ident.MatchString(named) && strings.HasSuffix(s[loc[2]:loc[3]], named)
}

// pathURL reports whether value is a path under a key naming an address,
// as in accessTokenTypeURL = "type.googleapis.com/envoy".
func pathURL(key, value string) bool {
	for _, w := range []string{"url", "uri", "endpoint"} {
		if strings.HasSuffix(key, w) {
			return strings.Contains(value, "/")
		}
	}
	return false
}

// exampleURL rejects a URL password whose host is reserved for
// documentation, as in "https://user:password@www.example.com".
func exampleURL(s string, loc []int) bool { return !exampleHost.MatchString(s[loc[1]:]) }
