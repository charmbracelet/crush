package redact

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var ctx = context.Background()

// Fake secrets are assembled at runtime so secret scanners do not flag the
// test source itself.
func fake(prefix string, n int) string {
	return prefix + strings.Repeat("a1B2", n/4+1)[:n]
}

var placeholderID = regexp.MustCompile(`#[0-9a-f]{6}\]`)

// noIDs drops the placeholder IDs from s, which vary between runs.
func noIDs(s string) string {
	return placeholderID.ReplaceAllString(s, "]")
}

// body returns s redacted, without the leading note or placeholder IDs.
func body(s string) string {
	out := Secrets(ctx, s)
	if _, rest, ok := strings.Cut(out, "]\n\n"); ok && strings.HasPrefix(out, "[Crush hid") {
		out = rest
	}
	return noIDs(out)
}

func TestSecretsHidesKnownFormats(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"anthropic-key":       fake("sk-ant-api03-", 40),
		"api-key":             fake("sk-proj-", 40),
		"aws-access-key":      "AKIA" + strings.Repeat("Z7", 8),
		"github-token":        fake("ghp_", 36),
		"gitlab-token":        fake("glpat-", 20),
		"slack-token":         fake("xoxb-", 30),
		"slack-webhook":       "https://hooks.slack.com/services/" + fake("T0", 9) + "/" + fake("B0", 9),
		"google-api-key":      fake("AIza", 35),
		"google-oauth-secret": fake("GOCSPX-", 28),
		"stripe-key":          fake("sk_live_", 24),
		"huggingface-token":   fake("hf_", 34),
		"npm-token":           fake("npm_", 36),
		"sendgrid-key":        fake("SG.", 22) + "." + fake("", 43),
		"groq-key":            fake("gsk_", 52),
		"xai-key":             fake("xai-", 80),
		"jwt":                 fake("eyJ", 20) + "." + fake("eyJ", 20) + "." + fake("", 20),
	}
	for kind, secret := range cases {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			got := noIDs(Secrets(ctx, "value: "+secret+" end"))
			require.NotContains(t, got, secret)
			require.Contains(t, got, "value: [REDACTED:"+kind+"] end")
			require.True(t, strings.HasPrefix(got, "[Crush hid 1 secret(s)"), got)
		})
	}
}

func TestSecretsKeepsContext(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"postgres://admin:" + fake("p", 12) + "@db.local:5432/app":          "postgres://admin:[REDACTED:url-password]@db.local:5432/app",
		"redis://:" + fake("p", 12) + "@cache:6379":                         "redis://:[REDACTED:url-password]@cache:6379",
		"postgres://u:p@ss" + fake("", 8) + "@host/db":                      "postgres://u:[REDACTED:url-password]@host/db",
		"https://x-access-token:" + fake("ghp_", 36) + "@github.com/o/r":    "https://x-access-token:[REDACTED:github-token]@github.com/o/r",
		"curl -H 'Authorization: Bearer " + fake("", 32) + "'":              "curl -H 'Authorization: Bearer [REDACTED:bearer-token]'",
		`{"auths":{"ghcr.io":{"auth":"` + fake("", 24) + `"}}}`:             `{"auths":{"ghcr.io":{"auth":"[REDACTED:docker-auth]"}}}`,
		"machine api.example.com login bob password " + fake("", 12) + "\n": "machine api.example.com login bob password [REDACTED:netrc-password]\n",
	}
	for in, want := range cases {
		require.Equal(t, want, body(in))
	}
}

func TestSecretsHidesAssignments(t *testing.T) {
	t.Parallel()

	for _, line := range []string{
		"DB_PASSWORD=%s",
		"export AWS_SECRET_ACCESS_KEY=%s",
		`"client_secret": "%s"`,
		"api-key: '%s'",
		`token := "%s"`,
		"     3|SERVICE_TOKEN=%s",
		`{\"api_key\":\"%s\"}`,
		`os.Setenv("API_KEY", "%s")`,
		`define('DB_PASSWORD', '%s');`,
		"DefaultEndpointsProtocol=https;AccountName=x;AccountKey=%s;",
		"APP_KEY=base64:%s",
		"    client-key-data: %s",
	} {
		secret := fake("Zx", 30)
		got := noIDs(Secrets(ctx, strings.Replace(line, "%s", secret, 1)))
		require.NotContains(t, got, secret, line)
		require.Contains(t, got, "[REDACTED:secret]", line)
	}

	// A quoted value with an escape, or no closing quote, is still hidden.
	require.Equal(t, `PASSWORD="[REDACTED:secret]\x"`, body(`PASSWORD="hunter2!long\x"`))
	require.Equal(t, `export API_KEY="[REDACTED:secret]`, body(`export API_KEY="abc123def456`))

	// A rejected assignment does not hide the secret right after it.
	require.Equal(t, "max_tokens=4096;api_key=[REDACTED:secret]", body("max_tokens=4096;api_key=Abc12345xyzQ"))

	// Passwords that are all letters and symbols still count.
	require.Equal(t, "DB_PASSWORD=[REDACTED:secret]", body("DB_PASSWORD=Xy!kq;Lm?pQzz"))
}

func TestSecretsHidesPrivateKeys(t *testing.T) {
	t.Parallel()

	keyBody := fake("MIIE", 64) + "\n" + fake("", 64)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\n" + keyBody + "\n-----END OPENSSH PRIVATE KEY-----"
	require.Equal(t, "before\n[REDACTED:private-key]\nafter", body("before\n"+key+"\nafter"))

	// Keys inside JSON, as in a service-account file.
	jsonKey := `{"private_key": "` + strings.ReplaceAll(key, "\n", `\n`) + `\n", "x": 1}`
	require.NotContains(t, Secrets(ctx, jsonKey), "MIIE")

	// A key cut off by truncation is hidden up to the footer, which stays.
	got := body("-----BEGIN RSA PRIVATE KEY-----\n" + keyBody + "\n\n(File has more lines. Use 'offset' to read beyond line 3)")
	require.Equal(t, "[REDACTED:private-key]\n\n(File has more lines. Use 'offset' to read beyond line 3)", got)

	// Text after a cut-off key survives.
	got = body("-----BEGIN RSA PRIVATE KEY-----\n" + keyBody + "\nDone. Wrote 3 files to disk, all good: yes")
	require.Equal(t, "[REDACTED:private-key]\nDone. Wrote 3 files to disk, all good: yes", got)

	// A key whose BEGIN line was not read still loses its body.
	tail := "    41|" + fake("", 64) + "\n    42|" + fake("", 20) + "\n    43|-----END RSA PRIVATE KEY-----\n    44|"
	require.Equal(t, "[REDACTED:private-key]\n    44|", body(tail))
}

func TestSecretsLeavesOrdinaryTextAlone(t *testing.T) {
	t.Parallel()

	for _, s := range []string{
		"",
		"hello world",
		"token := cfg.Options.Token",
		"password = os.Getenv(\"DB_PASSWORD\")",
		"max_tokens: 4096",
		"export GITHUB_TOKEN=$(gh auth token)",
		"type Secret struct { Token string }",
		"task-runner-for-the-whole-project",
		"see https://example.com/path@v1",
		"commit 3f2a9c1b8e7d6f5a4b3c2d1e0f9a8b7c6d5e4f3a",
		"AvgTokensPerSession: toFloat64(x)",
		"secretKey := sha256.Sum256(data)",
		"token := base64.StdEncoding.EncodeToString(b)",
		"hashed_password = hashlib.sha256(pw)",
		"apiKey: process.env.OPENAI_API_KEY2",
		`"tokenizer": "o200k_base"`,
		"PWD=/tmp/go-build123",
		"OLDPWD=/home/user/src2",
		"password=$DB_PASSWORD_2",
		"id: 8f14e45f-ceea-467f-a0e1-5ab1e2c3d4e5",
		`const header = "-----BEGIN PRIVATE KEY-----"` + "\nfunc parse() {}\n",
		"http://localhost:8080/path",
		"see nothttps://hooks.slack.com/services/T0/B0",
		`{"homepage":"http://localhost:3000","author":"a@b.com"}`,
		"const token = session?.accessToken",
		"apiKey: env.OPENAI_API_KEY!,",
		"token_url: https://oauth2.googleapis.com/token",
	} {
		require.Equal(t, s, Secrets(ctx, s))
	}
}

func TestSecretsIsIdempotent(t *testing.T) {
	t.Parallel()

	once := Secrets(ctx, "GITHUB_TOKEN="+fake("ghp_", 36)+"\nhttps://x-access-token:"+fake("ghs_", 36)+"@github.com")
	require.True(t, strings.HasPrefix(once, "[Crush hid 2 secret(s)"), once)
	require.Equal(t, once, Secrets(ctx, once))
}

func TestRestorePutsSecretsBack(t *testing.T) {
	t.Parallel()

	token, other := fake("ghp_", 36), "ghp_"+strings.Repeat("Q7z9", 9)
	file := "A=" + token + "\nB=" + other + "\n# see [REDACTED:secret]\n"
	seen := Hide(ctx, file)
	require.NotContains(t, seen, token)

	// An edit copied from what the model saw gets the real values back,
	// each in its own place.
	edited := strings.Replace(seen, "\nB=", "\nC=1\nB=", 1)
	got, err := Restore(ctx, file, edited)
	require.NoError(t, err)
	require.Equal(t, "A="+token+"\nC=1\nB="+other+"\n# see [REDACTED:secret]\n", got)

	// Text without placeholders, or with literal ones the file already
	// shows, is left alone.
	got, err = Restore(ctx, file, "x [REDACTED:secret] y")
	require.NoError(t, err)
	require.Equal(t, "x [REDACTED:secret] y", got)

	// A placeholder for a secret the file does not hold cannot be put back,
	// even when the file already holds other placeholders.
	elsewhere := Hide(ctx, "T="+fake("ghs_", 36))
	_, err = Restore(ctx, file, elsewhere)
	require.ErrorIs(t, err, ErrUnknownPlaceholder)
	_, err = Restore(ctx, "", seen)
	require.ErrorIs(t, err, ErrUnknownPlaceholder)

	// The same secret always gets the same placeholder.
	require.Equal(t, strings.TrimPrefix(Hide(ctx, "x "+token), "x "), strings.TrimPrefix(Hide(ctx, "y "+token), "y "))
}

func TestRestoreNestedSecret(t *testing.T) {
	t.Parallel()

	// The URL password rule hides a password holding a token hidden first.
	file := "https://u:pre" + fake("ghp_", 36) + "post@host\n"
	seen := Hide(ctx, file)
	got, err := Restore(ctx, file, seen)
	require.NoError(t, err)
	require.Equal(t, file, got)
}

func TestWindowHidesWhatTruncationKeeps(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	line := "log line GITHUB_TOKEN=" + token + " done\n"
	big := strings.Repeat(line, 20000)
	got := Window(ctx, big, 30000)
	require.False(t, strings.Contains(got[:30000], token), "the head kept a secret")
	require.False(t, strings.Contains(got[len(got)-30000:], token), "the tail kept a secret")
	require.True(t, strings.Contains(got, token), "the middle is left alone")
	require.Len(t, strings.Split(got, "\n"), 20001, "no line is cut")
	require.Equal(t, Hide(ctx, line), Window(ctx, line, 30000))
}

func TestSecretsHidesPasswordsWithoutDigits(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"DB_PASSWORD=correcthorsebatterystaple\n":        "DB_PASSWORD=[REDACTED:secret]\n",
		"     3|DB_PASS=monkeybusiness":                  "     3|DB_PASS=[REDACTED:secret]",
		"password: supersecretvalue  # prod\n":           "password: [REDACTED:secret]  # prod\n",
		`"api_key": "abcdefghijklmnop",`:                 `"api_key": "[REDACTED:secret]",`,
		`password: "correct horse battery staple"`:       `password: "[REDACTED:secret]"`,
		`{"passphrase": "lorem ipsum dolor sit"}`:        `{"passphrase": "[REDACTED:secret]"}`,
		`export CLIENT_SECRET='lettersonlyvalue'` + "\n": `export CLIENT_SECRET='[REDACTED:secret]'` + "\n",
	}
	for in, want := range cases {
		require.Equal(t, want, body(in), in)
	}
}

func TestSecretsKeepsNamesAndMessages(t *testing.T) {
	t.Parallel()

	for _, s := range []string{
		`secretName: "my-secret-name"`,
		`credentials: "same-origin"`,
		"token = tokenValue\n",
		`password: "must be at least 8 characters"`,
		`password: "Enter your password"`,
		`const tokenHeader = "X-Auth-Token"`,
		"password = hashedPassword\n",
		"secret: process.env.APP_SECRET\n",
		`api_key: "{{ .Values.apiKey }}"`,
		`token: "Bearer %s"`,
		"apiKey: undefined\n",
		`slog.Info("Blocking on WaitForTokenChange", "provider", providerID)`,
		"slog.Error(\"Failed to refresh token\",\n\t\"provider\", id)",
		"[]string{\n\t\"need_passphrase\",\n\t\"bad passphrase\",\n}",
		"token := &oauth.Token{\n",
		"h.cachedToken = restored\n",
		"providerCfg.APIKey = newAPIKey\n",
		`"required": ["access_token", "expires_in"]`,
		"passwordFile: /etc/pw/file\n",
		"      secretName: tls-certificate\n",
		"  existingSecret: my-postgres\n",
		"SECRET_BACKEND=kubernetes\n",
		"GITHUB_TOKEN_FILE=/run/secrets/token2\n",
	} {
		require.Equal(t, s, Secrets(ctx, s))
	}
}

func TestJSONHidesSecretsInStrings(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	in := `{"output":"line\n` + token + `\nGITHUB_TOKEN=` + token + `","size":12345678901234567890,"tags":["<b>"]}`
	got := JSON(ctx, in)
	require.NotContains(t, got, token)
	require.Equal(t, `{"output":"line\n[REDACTED:github-token]\nGITHUB_TOKEN=[REDACTED:github-token]","size":12345678901234567890,"tags":["<b>"]}`, noIDs(got))

	// Without secrets, the document is left byte for byte.
	clean := `{"b":1, "a":"x"}`
	require.Equal(t, clean, JSON(ctx, clean))
	require.Empty(t, JSON(ctx, ""))

	// Text that is not JSON is still cleaned.
	require.Equal(t, "TOKEN=[REDACTED:github-token]", noIDs(JSON(ctx, "TOKEN="+token)))
}

func TestAddedLeavesWhatWasThere(t *testing.T) {
	t.Parallel()

	mine, added := fake("ghp_", 36), fake("ghp_a", 35)
	for name, tc := range map[string]struct{ before, after, want string }{
		"nothing new":          {"use " + mine, "use " + mine, "use " + mine},
		"something less":       {"please use " + mine, "use " + mine, "use " + mine},
		"all of it":            {"", "é " + added, "é [REDACTED:github-token]"},
		"at the end":           {"use " + mine, "use " + mine + "\nTOKEN=" + added, "use " + mine + "\nTOKEN=[REDACTED:github-token]"},
		"in the middle":        {"use " + mine + " for è, " + mine, "use " + mine + " for é " + added + ", " + mine, "use " + mine + " for é [REDACTED:github-token], " + mine},
		"one for another":      {"use " + mine + " now", "use " + added + " now", "use [REDACTED:github-token] now"},
		"the value for a name": {"DB_PASSWORD= end", "DB_PASSWORD=hunter2hunter2 end", "DB_PASSWORD=[REDACTED:secret] end"},
	} {
		got := Added(ctx, tc.before, tc.after)
		require.NotContains(t, got, added, name)
		if i := strings.Index(got, notePrefix); i >= 0 {
			got = got[:i] + StripNote(got[i:])
		}
		require.Equal(t, tc.want, noIDs(got), name)
		require.Equal(t, tc.after, Added(WithEnabled(ctx, false), tc.before, tc.after), name)
	}
}

func TestWithEnabledFalseTurnsEverythingOff(t *testing.T) {
	t.Parallel()

	off := WithEnabled(ctx, false)
	s := "GITHUB_TOKEN=" + fake("ghp_", 36)
	require.Equal(t, s, Secrets(off, s))
	require.Equal(t, s, Hide(off, s))
	require.Equal(t, `{"o":"`+s+`"}`, JSON(off, `{"o":"`+s+`"}`))
	restored, err := Restore(off, "", Hide(ctx, s))
	require.NoError(t, err, "with redaction off, placeholders are plain text")
	require.Equal(t, Hide(ctx, s), restored)

	require.Equal(t, "GITHUB_TOKEN=[REDACTED:github-token]", noIDs(Hide(WithEnabled(off, true), s)))
}

// viewed returns content as the view tool numbers its lines.
func viewed(content string) string {
	var b strings.Builder
	for i, line := range strings.Split(content, "\n") {
		fmt.Fprintf(&b, "%6d|%s\n", i+1, line)
	}
	return b.String()
}

func TestRestoreFromViewOutput(t *testing.T) {
	t.Parallel()

	key := "-----BEGIN RSA PRIVATE KEY-----\n" + fake("MIIE", 64) + "\n" + fake("", 64) + "\n-----END RSA PRIVATE KEY-----"
	for name, file := range map[string]string{
		"pem":          "before\n" + key + "\nafter\n",
		"indented pem": "tls:\n  key: |\n    " + strings.ReplaceAll(key, "\n", "\n    ") + "\n",
	} {
		seen := Hide(ctx, viewed(file))
		require.NotContains(t, seen, "MIIE", name)
		got, err := Restore(ctx, file, placeholder.FindString(seen))
		require.NoError(t, err, name)
		require.Contains(t, file, got, name)
		require.Contains(t, got, "MIIE", name)
	}
}

func TestRestoreKeepsLiteralPlaceholders(t *testing.T) {
	t.Parallel()

	doc := "GITHUB_TOKEN=[REDACTED:github-token#3f9a1c]\n"
	got, err := Restore(ctx, doc, "export "+doc)
	require.NoError(t, err)
	require.Equal(t, "export "+doc, got)
}

func TestExposes(t *testing.T) {
	t.Parallel()

	file := "DB_PASSWORD=hunter2hunter2\nLEVEL=debug\n"
	require.NoError(t, Exposes(ctx, file, strings.Replace(file, "debug", "info", 1)))
	require.NoError(t, Exposes(ctx, file, "LEVEL=debug\n"), "deleting a secret exposes nothing")
	require.ErrorIs(t, Exposes(ctx, file, strings.Replace(file, "DB_PASSWORD", "DB_PW", 1)), ErrExposed)
	require.ErrorIs(t, Exposes(ctx, file, file+"NOTE=hunter2hunter2\n"), ErrExposed)
	require.NoError(t, Exposes(WithEnabled(ctx, false), file, "NOTE=hunter2hunter2\n"))
}

func TestNetrcThroughView(t *testing.T) {
	t.Parallel()

	got := Hide(ctx, viewed("machine api.example.com\n  login bob\n  password s3cr3tpassw0rd\n"))
	require.NotContains(t, got, "s3cr3tpassw0rd")
}

// TestSecretsLeavesConcatenationAlone verifies code that builds a secret
// from a variable is not mistaken for a quoted secret, so edits that touch
// it still match the file.
func TestSecretsLeavesConcatenationAlone(t *testing.T) {
	t.Parallel()
	for _, code := range []string{
		`env := "GITHUB_TOKEN="+githubToken+"\n"`,
		`line = "PASSWORD=" + pw + "\n"`,
	} {
		require.Equal(t, code, Hide(t.Context(), code))
	}
	// Real secrets that merely start or end with "+" stay hidden.
	for _, secret := range []string{
		`password: "hunter2hunter2"`,
		`password: "+hunter2hunter2"`,
		`api_key = "Zm9vYmFyYmF6+"`,
		`"password": "s3cr3t+pass+"`,
		`{"password":"+hunter2hunter2"}`,
	} {
		require.Contains(t, Hide(t.Context(), secret), "[REDACTED:secret", secret)
	}
}

// TestHideLeavesCommonOutputAlone covers shapes a false-positive sweep over
// grep output, docs, and source found the generic rule hiding, each paired
// with a real secret of the same shape that stays hidden.
func TestHideLeavesCommonOutputAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, s := range []string{
		// grep -n locations of files named for credentials.
		"internal/agent/managed_credentials.go:233:func mapManagedErr(ctx context.Context) error {",
		"auth/token.go:9:package token",
		// ARNs.
		`// "arn:aws:secretsmanager:us-east-1:123456789012:secret:SecretName-6RandomCharacters"`,
		// Code naming what it holds.
		"c.exchangetokenrequest2 = exchangetokenrequest2",
		"// Oauth2ClientCredentials: Oauth2ClientCredentials.",
		`const accessTokenCredsTypeURL = "type.googleapis.com/envoy.extensions.grpc_service.v3"`,
		// A function argument after a format string.
		`req, err := http.NewRequest("POST", fmt.Sprintf("%s/token", oauth2Endpoint), nil)`,
		// Placeholders documentation uses.
		"// `https://username:password@www.example.com/`.",
		`"secretAccessKey": "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",`,
		`"SecretAccessKey": "XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX",`,
	} {
		require.Equal(t, s, Hide(ctx, s))
	}
	for _, s := range []string{
		".env:3:API_KEY=" + fake("", 32),
		"config.yaml:12:password: " + fake("", 14) + "!9",
		"token:" + fake("", 32),
		"postgres://admin:" + fake("", 14) + "@db:5432/app",
		`os.Setenv("API_KEY", "` + fake("", 32) + `")`,
		`"secretAccessKey": "` + fake("", 40) + `",`,
	} {
		require.Contains(t, Hide(ctx, s), "[REDACTED:", s)
	}
}

// TestHideCatchesNearMisses pins secrets shaped like the output the
// generic rule now leaves alone: properties files read through grep,
// Telegram tokens, values echoing their keys, CSV pairs, connection
// strings, and URLs on real hosts.
func TestHideCatchesNearMisses(t *testing.T) {
	t.Parallel()
	j := func(p ...string) string { return strings.Join(p, "") }
	for _, c := range []struct{ name, s string }{
		{"1a properties grep -n colon sep", j("application.properties:5:spring.datasource.pass", "word:Xk9mQ2vR7tLw")},
		{"1b properties telegram colon sep (no grep)", j("telegram.bot.to", "ken:123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw")},
		{"1c log line telegram", j("loaded config TELEGRAM_BOT_TO", "KEN:123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw")},
		{"1d grep -n creds file key:value", j("creds.txt:3:admin_pass", "word:Xk9mQ2vR7tLw!")},
		{"1e api_key with colon in value", j("api_k", "ey:AC8f3a91:b72c4d9e0f1a2b3c")},
		{"1f grep -n yaml (space) sanity", j("config.yaml:12:pass", "word: Xk9mQ2vR7tLw!")},
		{"1g grep -n .env sanity", j(".env:3:API_K", "EY=Xk9mQ2vR7tLwXk9mQ2vR7tLw")},
		{"1h credentials user:pass", j("credentials:deploy:Xk9mQ2vR7tLw")},
		{"1i grep -rn of compact yaml/ini secret_key:", j("settings.ini:7:secret_k", "ey:Xk9mQ2vR7tLwPq")},
		{"2a camel quoted rootpassword", j(`rootPass`, `word: "rootpassword"`)},
		{"2b adminPassword letters yaml", j(`adminPass`, `word: adminpassword`)},
		{"2c env suffix with digits", j("SERVICE_ADMIN_PASS", "WORD_V2=password_v2")},
		{"2d json key suffix", j(`{"mysqlRootPass`, `word": "rootpassword"}`)},
		{"3a CSV quoted key unquoted value", j(`"pass`, `word",Xk9mQ2vR7tLw!`)},
		{"3b python tuple single quote key, number-ish secret", j(`('api_k`, `ey', a1B2c3D4e5F6g7H8)`)},
		{"3c log key, value", j(`set "SECRET_TO`, `KEN", Xk9mQ2vR7tLw`)},
		{"4a credentials config base64", j("GOOGLE_CREDENTIALS_CONFIG=ewogICJ0eXBlIjogInNlcnZpY2VfYWNjb3VudCIs")},
		{"4b secretConfig yaml", j("secretConfig: c2VjcmV0X2tleT1YazltUTJ2Ujd0THc=")},
		{"5a url password 'password'", "postgres://postgres:password@localhost:5432/app"},
		{"5b url password 'secret'", "mysql://root:secret@db:3306/app"},
		{"5d sql conn string EXAMPLE suffix", j("Server=db;Pass", "word=Xk9#mQ2vR7;Database=EXAMPLE_APP")},
		{"5e env value spans semicolon", j("DB_PASS", "WORD=Xk9mQ2vR7!;HOST=EXAMPLEHOST")},
		{"5f netrc password secret", j("machine api.x.com login bob pass", "word secret")},
		{"5g docker auth repeated", j(`"auth": "`, `aaaaaaaaaaaa"`)},
		{"5h netrc password token", j("machine api.x.com login bob pass", "word token")},
		{"5i github token has EXAMPLE (ignore, specific)", j("ghp_", "EXAMPLEaB3dE5fG7hJ9kL1mN3pQ5rS7tV9wX1yZ")},
		{"5j url password with EXAMPLE later in userinfo", j("https://u:Xk9mQ2vR7@EXAMPLE@host/")},
		{"5k azure conn", j("DefaultEndpointsProtocol=https;AccountName=x;Account", "Key=Xk9mQ2vR7tLwPq==;EndpointSuffix=EXAMPLE.net")},
		{"5l pem with EXAMPLE word in body", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAEXAMPLEq3Vd8Zx9Kp2Lm4Nq7Rs1Tu5Wv8Xy0Za3Bc6De9Fg2Hi\nMIIEowIBAAKCAQEAq3Vd8Zx9Kp2Lm4Nq7Rs1Tu5Wv8Xy0Za3Bc6De9Fg2Hi4Jk7\n-----END RSA PRIVATE KEY-----"},
		{"url key without a path", j("TOKEN_URL=", fake("", 24))},
		{"url on a host that only contains example.org", j("https://deploy:", fake("", 24), "@git.example.org.internal/repo.git")},
	} {
		require.Contains(t, Hide(t.Context(), c.s), "[REDACTED:", c.name)
	}
	// A URL password on a documentation host is an example.
	require.Equal(t, "https://user:password@www.example.com/", Hide(t.Context(), "https://user:password@www.example.com/"))
}

// TestHideLeavesBranchLabelsAlone covers a log field labelled by a branch or
// path that names credentials, paired with field-shaped secrets that stay
// hidden because a bare label or an assignment can hold a real one.
func TestHideLeavesBranchLabelsAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, s := range []string{
		"feat/managed-credentials: conflicts=1",
		"== fix/token-refresh: retries=3",
	} {
		require.Equal(t, s, Hide(ctx, s))
	}
	for _, s := range []string{
		"credentials: retries=3",
		"password: changed=true",
		"password: Summer=2024!",
		"secret: code=48213977",
		"credentials: card=4111111111111111",
		"credentials: api_key=12345678",
		"feat/managed-credentials: card=4111111111111111x",
		"API_TOKEN=abc=12345678",
		"DB_PASSWORD=admin=1234",
		"token: " + fake("", 24),
	} {
		require.Contains(t, Hide(ctx, s), "[REDACTED:", s)
	}
}
