package redact

import (
	"math/rand/v2"
	"os"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
)

// fullHide is hide as it was before rules searched only windows around
// their needles: each rule's regexp runs over all the text, or each line of
// it for rules searched line by line.
func fullHide(s string) (string, map[string]string) {
	originals := map[string]string{}
	for _, r := range rules {
		hay := s
		if r.fold {
			hay = asciiLower(s)
		}
		// Text a needle may be spelled in with foldRunes is searched whole.
		whole := r.fold && slices.ContainsFunc(foldRunes, func(f string) bool { return strings.Contains(s, f) })
		if !whole && !slices.ContainsFunc(r.needles, func(n string) bool { return strings.Contains(hay, n) }) {
			continue
		}
		if r.lineByLine() && !whole {
			s = fullLines(r, s, hay, originals)
		} else {
			s = r.replace(s, originals)
		}
	}
	return s, originals
}

// lineByLine reports whether r is one of the rules that were already
// searched line by line before windows, whose valid funcs saw one line at a time.
func (r rule) lineByLine() bool { return r.kind == "url-password" || r.kind == "secret" }

func fullLines(r rule, s, hay string, originals map[string]string) string {
	lines, hays := strings.Split(s, "\n"), strings.Split(hay, "\n")
	for i := range lines {
		if slices.ContainsFunc(r.needles, func(n string) bool { return strings.Contains(hays[i], n) }) {
			lines[i] = r.replace(lines[i], originals)
		}
	}
	return strings.Join(lines, "\n")
}

// fullExposes is Exposes as it was before it counted only where the hidden
// texts differ, but counting overlapping copies too.
func fullExposes(before, after string) error {
	hiddenBefore, originals := fullHide(before)
	hiddenAfter, _ := fullHide(after)
	for _, v := range originals {
		if v != "" && countAll(hiddenAfter, v) > countAll(hiddenBefore, v) {
			return ErrExposed
		}
	}
	return nil
}

// secretPieces returns text holding a secret of every rule, in the shapes
// that span lines too: PEM blocks whole, cut off, indented, in JSON and
// through view's line numbers, and multi-line bearer, basic, docker and
// netrc entries.
func secretPieces() []string {
	keyBody := fake("MIIE", 64) + "\n" + fake("", 64) + "\n" + fake("Q", 40)
	pem := "-----BEGIN RSA PRIVATE KEY-----\n" + keyBody + "\n-----END RSA PRIVATE KEY-----"
	return []string{
		"ANTHROPIC=" + fake("sk-ant-api03-", 40),
		"x := " + fake("sk-proj-", 40),
		"AKIA" + strings.Repeat("Z7", 8),
		"ref " + fake("ghp_", 36) + " end",
		fake("glpat-", 20),
		fake("xoxb-", 30),
		"https://hooks.slack.com/services/" + fake("T0", 9) + "/" + fake("B0", 9),
		fake("AIza", 35),
		fake("GOCSPX-", 28),
		fake("sk_live_", 24),
		fake("hf_", 34),
		fake("npm_", 36),
		"pypi-AgEIcHlwaS5vcmc" + fake("", 60),
		fake("SG.", 22) + "." + fake("", 43),
		"dop_v1_" + strings.Repeat("ab12", 16),
		fake("gsk_", 52),
		fake("xai-", 80),
		fake("r8_", 34),
		"shpat_" + strings.Repeat("ab12", 8),
		fake("lin_api_", 40),
		fake("eyJ", 20) + "." + fake("eyJ", 20) + "." + fake("", 20),
		"postgres://admin:" + fake("p", 12) + "@db.local:5432/app",
		"Authorization: Bearer " + fake("", 32),
		"Authorization: Bearer\n\n   " + fake("", 32),
		"authorization:\n  basic\n\n " + fake("", 24) + "==",
		`{"auths":{"r":{"auth":"` + fake("", 24) + `"}}}`,
		"{\n  \"auth\"\n  :\n\n  \"" + fake("", 24) + "\"\n}",
		"machine h login bob password " + fake("", 12),
		"machine h\n  login bob\n\n  password\n  " + fake("", 12),
		"machine h\n  login\n\n  bob\n  password " + fake("", 12),
		viewed("machine h\n  login bob\n\n  password " + fake("", 14)),
		"DB_PASSWORD=" + fake("Zx", 30),
		`"client_secret": "` + fake("Zx", 30) + `"`,
		pem,
		"key: |\n    " + strings.ReplaceAll(pem, "\n", "\n    "),
		`{"private_key": "` + strings.ReplaceAll(pem, "\n", `\n`) + `\n"}`,
		viewed(pem),
		fake("", 64) + "\n" + fake("", 64) + "\n-----END RSA PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----\n" + keyBody + "\n\n(File has more lines)",
		`const header = "-----BEGIN PRIVATE KEY-----"`,
	}
}

// fillers are ordinary lines, some holding needles but no secret.
var fillers = []string{
	"", "", "  ", "\t", "func main() {", "}", "token := cfg.Token", "// see the auth docs",
	"password = os.Getenv(\"DB_PASSWORD\")", "if err != nil { return err }", "task-runner",
	"login page", "basic usage", "bearer of news", "12|", "   7|", "AAAAAAAAAAAAAAAAAAAAAAAA",
	"-----END RSA PRIVATE KEY-----", "x = \"PRIVATE KEY\"", "\"auth\":", "authorization:",
}

// synthetic returns a file of random fillers and secret pieces, with CRLF
// line ends when crlf is set.
func synthetic(rng *rand.Rand, lines int, crlf bool) string {
	pieces := secretPieces()
	var b strings.Builder
	for range lines {
		if rng.IntN(3) == 0 {
			b.WriteString(pieces[rng.IntN(len(pieces))])
		} else {
			b.WriteString(fillers[rng.IntN(len(fillers))])
		}
		b.WriteString("\n")
	}
	s := b.String()
	if crlf {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

// randomEdit changes s the ways an edit can: a key renamed, text deleted,
// text from elsewhere in the file or a secret copied in, or a span replaced.
func randomEdit(rng *rand.Rand, s string, secrets []string) string {
	at := func() int { return rng.IntN(len(s) + 1) }
	span := func() (int, int) {
		i := at()
		return i, min(len(s), i+rng.IntN(200))
	}
	switch rng.IntN(6) {
	case 0:
		for _, k := range []string{"PASSWORD", "Bearer", "auth", "login", "BEGIN", "END", "secret", "\n"} {
			if i := strings.Index(s[at():], k); i >= 0 && rng.IntN(2) == 0 {
				return strings.Replace(s, k, "X", 1)
			}
		}
		return s + "x"
	case 1:
		i, j := span()
		return s[:i] + s[j:]
	case 2:
		i, j := span()
		k := at()
		return s[:k] + s[i:j] + s[k:]
	case 3:
		if len(secrets) == 0 {
			return "\n" + s
		}
		v := secrets[rng.IntN(len(secrets))]
		k := at()
		// Sometimes only part of it, to split a copy across the edit.
		if rng.IntN(2) == 0 {
			v = v[rng.IntN(len(v)):]
		}
		return s[:k] + v + s[k:]
	case 4:
		i, j := span()
		k, l := span()
		if i > k {
			i, j, k, l = k, l, i, j
		}
		return s[:i] + s[k:l] + s[max(i, j):]
	default:
		k := at()
		return s[:k] + "\r\n" + s[k:]
	}
}

func TestHideMatchesFullScan(t *testing.T) {
	t.Parallel()

	self, err := os.ReadFile("redact_test.go")
	require.NoError(t, err)
	rng := rand.New(rand.NewPCG(1, 2))
	texts := []string{string(self), strings.ReplaceAll(string(self), "\n", "\r\n")}
	for i := range 300 {
		texts = append(texts, synthetic(rng, 5+rng.IntN(60), i%4 == 0))
	}
	for i, s := range texts {
		for range 3 {
			got, gotOriginals := hide(s)
			want, wantOriginals := fullHide(s)
			require.Equal(t, want, got, "text %d", i)
			require.Equal(t, wantOriginals, gotOriginals, "text %d", i)
			s = randomEdit(rng, s, nil)
		}
	}
}

func TestExposesMatchesFullCount(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(3, 4))
	exposed := 0
	for i := range 3000 {
		before := synthetic(rng, 5+rng.IntN(40), i%4 == 0)
		_, originals := hide(before)
		var secrets []string
		for _, v := range originals {
			if v != "" {
				secrets = append(secrets, v)
			}
		}
		slices.Sort(secrets)
		after := before
		for range 1 + rng.IntN(3) {
			after = randomEdit(rng, after, secrets)
		}
		want := fullExposes(before, after)
		require.Equal(t, want, Exposes(ctx, before, after), "before:\n%q\nafter:\n%q", before, after)
		if want != nil {
			exposed++
		}
	}
	// The edits expose a secret often enough to test both answers.
	require.Greater(t, exposed, 300)
}

// TestExposesAtEditEdges covers copies of a secret that straddle where the
// file changes, and edits at its ends and inside a key.
func TestExposesAtEditEdges(t *testing.T) {
	t.Parallel()

	pw := fake("Pw", 16)
	file := "DB_PASSWORD=" + pw + "\nLEVEL=debug\n"
	cases := map[string]struct {
		before, after string
		exposed       bool
	}{
		// The copy starts in text both share and ends in the edit.
		"starts before the edit": {file + "NOTE=" + pw[:8] + "\n", file + "NOTE=" + pw + "\n", true},
		// The copy starts in the edit and ends in text both share.
		"ends after the edit": {file + "NOTE=" + pw[8:] + "\n", file + "NOTE=" + pw + "\n", true},
		"at the start":        {file, pw + "\n" + file, true},
		"at the end":          {file, file + pw, true},
		"crlf":                {strings.ReplaceAll(file, "\n", "\r\n") + "NOTE=" + pw[:8] + "\r\n", strings.ReplaceAll(file, "\n", "\r\n") + "NOTE=" + pw + "\r\n", true},
		"renamed key":         {file, strings.Replace(file, "DB_PASSWORD", "DB_PW", 1), true},
		"unrelated":           {file, strings.Replace(file, "debug", "info", 1), false},
		"copy kept hidden":    {file, file + "OTHER_PASSWORD=" + pw + "\n", false},
	}
	keyBody := fake("MIIE", 64) + "\n" + fake("", 64) + "\n" + fake("", 64)
	pem := "-----BEGIN RSA PRIVATE KEY-----\n" + keyBody + "\n-----END RSA PRIVATE KEY-----\n"
	lines := strings.Split(keyBody, "\n")
	// Both halves of the split line stay hidden, by the two key rules.
	cases["pem edited in the middle"] = struct {
		before, after string
		exposed       bool
	}{"a\n" + pem + "b\n", "a\n" + strings.Replace(pem, lines[1], lines[1][:32]+`"`+lines[1][32:], 1) + "b\n", false}
	// The body stays hidden by the rule for cut-off keys.
	cases["pem armor broken"] = struct {
		before, after string
		exposed       bool
	}{"a\n" + pem + "b\n", "a\n" + strings.Replace(pem, "-----BEGIN", "----BEGIN", 1) + "b\n", false}
	cases["text after pem"] = struct {
		before, after string
		exposed       bool
	}{"a\n" + pem + "b\n", "a\n" + pem + "c\n", false}
	for name, c := range cases {
		want := error(nil)
		if c.exposed {
			want = ErrExposed
		}
		require.Equal(t, want, fullExposes(c.before, c.after), name)
		require.Equal(t, want, Exposes(ctx, c.before, c.after), name)
	}
}

// chars reports whether every character re can match passes ok, folding
// literals through their whole case orbit where re ignores case.
func chars(re *syntax.Regexp, ok func(rune) bool) bool {
	switch re.Op {
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return false
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			if slices.ContainsFunc(foldOrbit(r, re.Flags&syntax.FoldCase != 0), func(c rune) bool { return !ok(c) }) {
				return false
			}
		}
	case syntax.OpCharClass:
		for i := 0; i < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				if !ok(r) {
					return false
				}
			}
		}
	}
	for _, sub := range re.Sub {
		if !chars(sub, ok) {
			return false
		}
	}
	return true
}

// foldOrbit returns r and, when fold is set, every rune (?i) matches it as.
func foldOrbit(r rune, fold bool) []rune {
	orbit := []rune{r}
	if !fold {
		return orbit
	}
	for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
		orbit = append(orbit, c)
	}
	return orbit
}

func parseRule(t *testing.T, r rule) *syntax.Regexp {
	t.Helper()
	re, err := syntax.Parse(r.re.String(), syntax.Perl)
	require.NoError(t, err)
	return re
}

// folds reports whether any literal in re ignores case.
func folds(re *syntax.Regexp) bool {
	return re.Op == syntax.OpLiteral && re.Flags&syntax.FoldCase != 0 || slices.ContainsFunc(re.Sub, folds)
}

// separator reports whether re is a repetition that can match a line break,
// which is how the rules with spaced windows join their words.
func separator(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		return !chars(re, func(c rune) bool { return c != '\n' })
	}
	return false
}

// TestWindowsHoldEveryMatch checks what each window relies on in its rule's
// regexp, so a rule added with no window, or one its regexp outgrows, fails
// here: rules searched line by line match no line break, key rules match
// only pemBytes, and spaced windows reach over as many words as the
// regexp's separators join and count as blank all those separators match.
func TestWindowsHoldEveryMatch(t *testing.T) {
	t.Parallel()

	for i, r := range rules {
		re := parseRule(t, r)
		require.Equal(t, r.fold, folds(re), "rule %d (%s): fold must be set exactly when its regexp ignores case", i, r.kind)
		switch w := r.window.(type) {
		case nil:
			t.Errorf("rule %d (%s) has no window", i, r.kind)
		case line:
			require.True(t, chars(re, func(c rune) bool { return c != '\n' }), "rule %d (%s) matches a line break but is searched line by line", i, r.kind)
		case pemBlock, pemTail:
			require.Equal(t, "private-key", r.kind, "rule %d", i)
			require.True(t, chars(re, func(c rune) bool { return c < 0x80 && pemBytes[c] }), "rule %d (%s) matches bytes outside pemBytes", i, r.kind)
		case spaced:
			require.Equal(t, syntax.OpConcat, re.Op, "rule %d (%s)", i, r.kind)
			needle := slices.IndexFunc(re.Sub, func(sub *syntax.Regexp) bool {
				lit := strings.ToLower(string(sub.Rune))
				return sub.Op == syntax.OpLiteral && slices.ContainsFunc(r.needles, func(n string) bool { return strings.Contains(lit, n) })
			})
			require.GreaterOrEqual(t, needle, 0, "rule %d (%s): no top-level literal holds a needle", i, r.kind)
			back := len(slices.DeleteFunc(slices.Clone(re.Sub[:needle]), func(sub *syntax.Regexp) bool { return !separator(sub) }))
			fwd := len(slices.DeleteFunc(slices.Clone(re.Sub[needle:]), func(sub *syntax.Regexp) bool { return !separator(sub) }))
			require.Equal(t, back, w.back, "rule %d (%s): words before the needle", i, r.kind)
			require.Equal(t, fwd, w.fwd, "rule %d (%s): words after the needle", i, r.kind)
			for _, sub := range re.Sub {
				if separator(sub) {
					require.True(t, chars(sub, func(c rune) bool { return c == '\n' || strings.ContainsRune(w.blanks, c) }),
						"rule %d (%s): separator %s matches what blanks %q lacks", i, r.kind, sub, w.blanks)
				}
				// Words cross no line, or the window could not count them.
				require.True(t, separator(sub) || chars(sub, func(c rune) bool { return c != '\n' }), "rule %d (%s): %s", i, r.kind, sub)
			}
		default:
			t.Errorf("rule %d (%s) has window %T, which this test does not check", i, r.kind, w)
		}
	}
}

// TestFoldRunesCoverNeedles checks that foldRunes holds every non-ASCII rune
// a rule that ignores case matches one of its literals' letters as, since
// needles searched for in asciiLower(s) miss those.
func TestFoldRunesCoverNeedles(t *testing.T) {
	t.Parallel()

	var walk func(re *syntax.Regexp, r rule)
	walk = func(re *syntax.Regexp, r rule) {
		if re.Op == syntax.OpLiteral && re.Flags&syntax.FoldCase != 0 {
			for _, c := range re.Rune {
				for _, f := range foldOrbit(c, true) {
					if f >= 0x80 {
						require.True(t, slices.Contains(foldRunes, string(f)), "%s: %q folds to %U, which foldRunes lacks", r.kind, c, f)
					}
				}
			}
		}
		for _, sub := range re.Sub {
			walk(sub, r)
		}
	}
	for _, r := range rules {
		walk(parseRule(t, r), r)
	}
}

// TestHideFindsFoldedNeedles covers needles spelled with foldRunes, which
// (?i) matches though asciiLower(s) does not hold them, far from any plain
// one or with none at all.
func TestHideFindsFoldedNeedles(t *testing.T) {
	t.Parallel()

	for _, s := range []string{
		"login bob pa\u017fsword Hunter2Hunter2x\nfoo\nbar\nbaz\npassword\n",
		"machine h login bob pa\u017f\u017fword Hunter2Hunter2x\nfoo\nbar\nbaz\npassword\n",
		"Authorization: Ba\u017fic " + strings.Repeat("Qx9", 8) + "\nfoo\nbar\nbasic usage\n",
		"login bob pa\u017fsword Hunter2Hunter2x\n",
		"API_\u212aEY=Zx81Zx81Zx81Zx81\n",
	} {
		got, gotOriginals := hide(s)
		want, wantOriginals := fullHide(s)
		require.Equal(t, want, got, s)
		require.Equal(t, wantOriginals, gotOriginals, s)
		require.Contains(t, got, placeholderPrefix, s)
	}
}

// TestSecretPiecesCoverEveryRule checks that the pieces the comparisons
// with a full scan build their text from hold a secret of every rule.
func TestSecretPiecesCoverEveryRule(t *testing.T) {
	t.Parallel()

	pieces := secretPieces()
	for i, r := range rules {
		require.True(t, slices.ContainsFunc(pieces, func(p string) bool { return r.replace(p, map[string]string{}) != p }),
			"rule %d (%s) hides nothing in secretPieces", i, r.kind)
	}
}

// TestMatchesHoldANeedle checks that every match a rule's regexp can find,
// from any position, holds one of its needles, as windows are built only
// around needles.
func TestMatchesHoldANeedle(t *testing.T) {
	t.Parallel()

	self, err := os.ReadFile("redact_test.go")
	require.NoError(t, err)
	rng := rand.New(rand.NewPCG(5, 6))
	texts := append(secretPieces(), string(self))
	for range 50 {
		texts = append(texts, synthetic(rng, 40, false))
	}
	for _, s := range texts {
		for i, r := range rules {
			hay := s
			if r.fold {
				hay = asciiLower(s)
			}
			for pos := 0; pos < len(s); {
				loc := r.re.FindStringIndex(s[pos:])
				if loc == nil {
					break
				}
				a, b := pos+loc[0], pos+loc[1]
				require.True(t, slices.ContainsFunc(r.needles, func(n string) bool { return strings.Contains(hay[a:b], n) }),
					"rule %d (%s) matched %q, which holds no needle", i, r.kind, s[a:b])
				pos = a + 1
			}
		}
	}
}

// TestExposesCountsOverlappingCopies covers secrets whose start repeats at
// their end, so that copies overlap: a count that skips overlaps gives the
// span where the texts differ a different answer from the whole text.
func TestExposesCountsOverlappingCopies(t *testing.T) {
	t.Parallel()

	v := "Pw9xPw9xPw9x"
	cases := map[string]struct {
		before, after string
		exposed       bool
	}{
		// The note holds three overlapping copies before and after, but a
		// skipping count finds one before and two after in the whole text,
		// and one in each span.
		"copies regrouped": {
			"DB_PASSWORD=" + v + "\nNOTE=Pw9xPw9xPw9xPw9xPw9x",
			"DB_PASSWORD=" + v + "\nNOTE=Pw9xPw9xPw9xPw9xP\nPw9xPw9xPw9xw9x",
			false,
		},
		// Joining the lines makes two overlapping copies of one, which a
		// skipping count in the span misses.
		"copies joined": {
			"DB_PASSWORD=" + v + "\nNOTE=Pw9xPw9x\n\n-\n" + v + "-",
			"DB_PASSWORD=" + v + "\nNOTE=Pw9xPw9xPw9xPw9x-",
			true,
		},
		// Found by fuzzing: thirteen zeros hold one more overlapping copy
		// than twelve, but a skipping count finds one in each whole text,
		// and none in the span of before but one in that of after.
		"run of a repeated byte": {
			"0000\\\"auth\\\"   :    \\\"00000000 000000000000",
			"0000\\\"auth\\\"   :    \\\"00000000 0000000000000",
			true,
		},
	}
	for name, c := range cases {
		want := error(nil)
		if c.exposed {
			want = ErrExposed
		}
		require.Equal(t, want, fullExposes(c.before, c.after), name)
		require.Equal(t, want, Exposes(ctx, c.before, c.after), name)
	}
}

// TestSpanCountMatchesFullCount checks the argument Exposes rests on: a
// secret is in after more often than in before exactly when it is in the
// span where they differ, widened by its length less one, more often.
func TestSpanCountMatchesFullCount(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(9, 9))
	rs := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = "ab"[rng.IntN(2)]
		}
		return string(b)
	}
	for range 200000 {
		v := []string{"a", "aa", "aba", "abab", "aab", "aaa", "abaab"}[rng.IntN(7)]
		before := rs(rng.IntN(16))
		i := rng.IntN(len(before) + 1)
		j := min(len(before), i+rng.IntN(5))
		after := before[:i] + rs(rng.IntN(5)) + before[j:]
		pre, suf := commonEnds(before, after)
		m := len(v) - 1
		b := before[max(0, pre-m):min(len(before), len(before)-suf+m)]
		a := after[max(0, pre-m):min(len(after), len(after)-suf+m)]
		require.Equal(t, countAll(after, v)-countAll(before, v), countAll(a, v)-countAll(b, v),
			"v=%q before=%q after=%q", v, before, after)
	}
}
