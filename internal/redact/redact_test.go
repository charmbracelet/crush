package redact

import (
	"context"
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

// body returns s redacted, without the leading note.
func body(s string) string {
	out := Secrets(ctx, s)
	if _, rest, ok := strings.Cut(out, "]\n\n"); ok && strings.HasPrefix(out, "[Crush hid") {
		return rest
	}
	return out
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
			got := Secrets(ctx, "value: "+secret+" end")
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
		got := Secrets(ctx, strings.Replace(line, "%s", secret, 1))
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

func TestAddsPlaceholder(t *testing.T) {
	t.Parallel()

	require.True(t, AddsPlaceholder(ctx, "TOKEN=real", "TOKEN=[REDACTED:secret]"))
	require.False(t, AddsPlaceholder(ctx, "TOKEN=real", "TOKEN=other"))
	require.False(t, AddsPlaceholder(ctx, "x [REDACTED:secret]", "y [REDACTED:secret]"))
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
	require.Equal(t, `{"output":"line\n[REDACTED:github-token]\nGITHUB_TOKEN=[REDACTED:github-token]","size":12345678901234567890,"tags":["<b>"]}`, got)

	// Without secrets, the document is left byte for byte.
	clean := `{"b":1, "a":"x"}`
	require.Equal(t, clean, JSON(ctx, clean))
	require.Empty(t, JSON(ctx, ""))

	// Text that is not JSON is still cleaned.
	require.Equal(t, "TOKEN=[REDACTED:github-token]", JSON(ctx, "TOKEN="+token))
}

func TestWithEnabledFalseTurnsEverythingOff(t *testing.T) {
	t.Parallel()

	off := WithEnabled(ctx, false)
	s := "GITHUB_TOKEN=" + fake("ghp_", 36)
	require.Equal(t, s, Secrets(off, s))
	require.Equal(t, s, Hide(off, s))
	require.Equal(t, `{"o":"`+s+`"}`, JSON(off, `{"o":"`+s+`"}`))
	require.False(t, AddsPlaceholder(off, "", "[REDACTED:secret]"))

	require.Equal(t, "GITHUB_TOKEN=[REDACTED:github-token]", Hide(WithEnabled(off, true), s))
}
