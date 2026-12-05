---
title: Provider and Model Commands
summary: Configure OAuth providers, quotas, gateways, model catalogs, plugins, and large or small models from one reference.
description: Reference every provider and model command, OAuth flow, usage meter, jq gateway, catalog mapping, plugin install, reasoning tier, sampling flag, and pricing field.
tags: Command Reference, provider, model, provider add, model large, model small
---

## Command Reference

The sections below read like CLI help. Entity commands use `add` to create or
update something and `remove` (or `rm`) to delete it. Booleans accept
`true/false/1/0/yes/no`, in any case.

```text
Available Commands:
  provider      Manage model providers
  model         Manage models and model selection
  mcp           Manage MCP servers
  lsp           Manage language servers
  hook          Manage hooks
  tool          Manage custom agent tools
  permissions   Configure tool permissions
  option        Configure general Crush behavior
```

### provider

Manage model providers.

```text
Usage:
  provider [command]

Available Commands:
  add       Add or update a provider
  remove    Remove a provider and its custom models
  rm        Alias for remove
```

#### `provider add`

Add a provider, or update an existing provider with the same ID. Calling it
again for the same ID merges the new flags into the existing entry, and that
includes the providers Crush ships with: `provider add openai --extra-header
...` tweaks the built-in OpenAI provider rather than replacing it.

```text
Usage:
  provider add <id> [flags]

Flags:
      --name string                 display name
      --type string                 provider type (completions, responses, messages, ollama, …)
      --api-key string              API key
      --base-url string             API base URL
      --disable bool                disable without removing
      --flat-rate bool              use flat-rate billing
      --discover-models bool        auto-discover and merge provider models
      --system-prompt-prefix string text prepended to the system prompt
      --extra-header key value      add an HTTP header (repeatable)
      --extra-body JSON             merge a JSON object into request bodies
      --provider-options JSON       merge a provider-specific JSON object
      --aws-auth-refresh string     command run when AWS credentials expire (Bedrock only)
      --oauth-kind string           oauth or api_key (default oauth)
      --oauth-flow string           auto, browser, or device (default auto)
      --oauth-issuer URL            authorization server to discover endpoints from
      --oauth-client-id string      OAuth client ID
      --oauth-client-secret string  OAuth client secret (confidential clients)
      --oauth-scope string          request a scope (repeatable)
      --oauth-refresh-scope string  scope a refresh names instead (repeatable)
      --oauth-auth-url URL          authorization endpoint
      --oauth-token-url URL         token endpoint
      --oauth-device-url URL        device authorization endpoint (RFC 8628)
      --oauth-redirect-uri URI      loopback redirect URI the server registered
      --oauth-callback-port int     loopback port for the browser flow
      --oauth-param key value       extra authorization parameter (repeatable)
      --oauth-secret-basic bool     send the client secret with HTTP Basic auth
      --oauth-token-header key value  header sent to the token endpoint (repeatable)
      --oauth-token-encoding string  form or json (default form)
      --usage-url URL               endpoint reporting the quota left
      --usage-method string         HTTP method for the quota call (default GET)
      --usage-body JSON             request body for the quota call (default {})
      --usage-groups PATH           gjson path to the groups holding meters
      --usage-group-label string    field naming each group (default displayName)
      --usage-meters PATH           gjson path to the meters (default buckets)
      --usage-label string          field naming each meter (default displayName)
      --usage-remaining string      field with the fraction or amount left
      --usage-spent-percent string  field with the percent already spent (0-100)
      --usage-reset string          field with the RFC 3339 reset time
      --usage-title string          label for a meter that carries none
      --usage-window string         field with a short meter tag (default window)
      --usage-model-group PREFIX GROUP  model id prefix to group (repeatable)
      --gateway-request JQ          jq program rewriting each request
      --gateway-response JQ         jq program rewriting each response
      --gateway-http1 bool          speak HTTP/1.1 rather than negotiate HTTP/2
      --catalog-url URL             endpoint listing the provider's models
      --catalog-method string       HTTP method for the catalog call (default GET)
      --catalog-body JSON           request body for the catalog call (default {})
      --catalog-program JQ          jq program reading that listing into models
      --catalog-header key value    header sent only with the catalog call (repeatable)
```

```bash
provider add deepseek \
  --type completions \
  --base-url "https://api.deepseek.com/v1" \
  --api-key "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
```

The type describes the API format the provider speaks: `completions`
(OpenAI chat completions), `responses` (OpenAI responses), or `messages`
(Anthropic messages). Local providers with a registered enricher (ollama,
litellm, lmstudio, …) keep their own type. Legacy values (`openai`,
`openai-compat`, `anthropic`, …) are migrated automatically at load.

Headers whose value resolves to the empty string (an unset `$VAR`, a
`$(...)` that prints nothing, or a literal `""`) are dropped from the
outgoing request. This makes env-gated headers safe:

```bash
provider add openai \
  --extra-header OpenAI-Organization "$OPENAI_ORG_ID"
```

If `OPENAI_ORG_ID` is unset, the header is simply not sent.

#### `provider remove`

Remove a provider and all custom models registered on it.

```text
Usage:
  provider remove <id>
  provider rm <id>
```


#### OAuth providers

A provider authenticates with `--api-key` unless the `--oauth-*` flags
declare a flow. Any `--oauth-*` flag marks the provider as one that signs
in, which is what makes `crush login <id>` work for a provider Crush does
not ship:

```bash
provider add example \
  --type openai-compat \
  --base-url "https://api.example.com/v1" \
  --oauth-issuer "https://auth.example.com" \
  --oauth-client-id crush \
  --oauth-scope openid \
  --oauth-scope offline_access
```

Endpoints left blank are discovered from the issuer's well-known documents
(RFC 8414). The browser flow (authorization code with PKCE and a loopback
redirect) is the default, falling back to the device flow (RFC 8628) when no
callback can be served — or pin it with `--oauth-flow device`. Tokens are
persisted and refreshed like the built-in subscription providers, and the
models the credential unlocks are discovered once the sign-in lands.

Servers that need a fixed redirect, nonstandard endpoints, or an extra
parameter such as `audience` are covered by `--oauth-redirect-uri`,
`--oauth-auth-url`/`--oauth-token-url`/`--oauth-device-url`, and
`--oauth-param`. Confidential clients whose server expects HTTP Basic auth
set `--oauth-secret-basic true`.

Some token endpoints need extra headers on every call, such as a tenant or an
API version. `--oauth-token-header KEY VALUE` (repeatable) declares them. A
server that takes JSON bodies instead of the RFC 6749 form encoding
sets `--oauth-token-encoding json`; with JSON, the authorization-code exchange
also carries the flow's state, which those servers expect:

```bash
provider add example \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --oauth-token-header X-Tenant "example-tenant" \
  --oauth-token-encoding json
```

The equivalent JSON lives under the provider's `auth` object:

```json
{
  "providers": {
    "example": {
      "type": "openai-compat",
      "base_url": "https://api.example.com/v1",
      "auth": {
        "issuer": "https://auth.example.com",
        "client_id": "crush",
        "scopes": ["openid", "offline_access"]
      }
    }
  }
}
```

#### Remaining quota

A plan that reports how much allowance is left can be read without any Crush
code: declare where the report lives, and `crush usage` prints it.

```bash
provider add example \
  --usage-url "https://api.example.com/v1/remaining-quota" \
  --usage-method POST \
  --usage-groups groups
```

```text
$ crush usage
Example Plan
  Standard Models · Weekly Limit Remaining: 1% used · resets in 6d 22h
  Standard Models · Five Hour Limit Remaining: 1% used · resets in 3h 57m
```

The response is walked with [gjson](https://github.com/tidwall/gjson) paths.
`--usage-groups` names the groups holding the meters (each contributing a
label), `--usage-meters` names the meters inside them, and `--usage-label` /
`--usage-remaining` / `--usage-reset` name the fields within each meter.
Those three default to `displayName`, `remainingFraction`, and `resetTime`,
and `--usage-meters` defaults to `buckets`, so the declaration above needs
nothing else. For a response that is a single flat value, set
`--usage-meters .` and name the field with `--usage-remaining`;
`--usage-title` labels it. `--usage-window` names a field carrying a short
tag for the meter (`5h`, `weekly`), which is what the header shows.

A remaining value of 1 or less is read as a share of the allowance, and
anything larger as an amount, such as a credit balance. A plan that instead
reports the other side of the same allowance — what has been spent — names
that field with `--usage-spent-percent`, as a whole percentage from 0 to 100,
and the meter shows its complement. The unit is in the flag name because the
number alone cannot carry it: a plan 1% spent and a plan fully spent are both
written as `1`. The provider's credential (its login token or API key) and
`--extra-header` values are sent with the request.

The same figures appear in the UI while the model is in use: the header
shows a compact `◆ 5h 99% · weekly 99%` for the current model, and the
sidebar spells the limits out with their refill times. When a plan reports
different limits per model family, `--usage-model-group PREFIX GROUP`
(repeatable) maps a model id to the group its allowance comes from, so the
display shows the two limits that apply rather than every limit on the plan:

```bash
provider add example \
  --usage-url "https://api.example.com/quota" \
  --usage-groups groups \
  --usage-model-group fast "Fast models" \
  --usage-model-group pro "Pro models"
```

A provider with one plan-wide allowance needs no mapping at all: every meter
applies. With a mapping declared, a model id it does not cover shows nothing,
because one family's limits beside another's model reads as a plan being spent
when it is not.

#### Gateway adapters

Some plans are served by a gateway whose wire format differs from the API the
SDK speaks: a different envelope, different model naming, a differently framed
stream. `--gateway-request` and `--gateway-response` declare that translation
as jq programs, so the provider stays configuration and Crush stays
provider-blind.

The request program receives

```json
{"method": "POST", "url": "…", "headers": {}, "body": {}, "request_id": "…", "token": "…"}
```

and returns any of `url` (the request is re-addressed, and the Host header with
it), `headers` to set, `drop_headers` to remove, and `body` to replace. A
gateway needs both programs; with only one, it is skipped with a warning:

```bash
provider add example \
  --type google \
  --base-url "https://api.example.com/" \
  --gateway-request '
      .url as $u | .body as $b | .token as $t | .request_id as $id
      | {url: ("https://gateway.example.com/v1internal:" + ($u | capture(":(?<v>[a-zA-Z]+)").v)),
         headers: {Authorization: ("Bearer " + $t), "Content-Type": "application/json"},
         drop_headers: ["x-goog-api-key"],
         body: {model: $b.model, requestId: $id, request: $b}}' \
  --gateway-response 'if .event then [(.data.response // .data)] else (.body.response // .body) end'
```

The response program runs once per reply: for a plain body it receives
`{status, headers, body, request_id, token}` and returns the replacement body;
for a server-sent event stream it receives `{event: true, status, headers,
data, final, request_id, token}` and returns an **array** of replacement
events, which may be empty to drop one or longer to append synthesized ones.
`final` marks the last event, which means a rewritten stream trails the
upstream by one event; events whose data is not JSON pass through untouched.
An event's own name, when the stream carries one, is framing rather than data
and is carried over verbatim, because a reader dispatches on it.
Both programs are compiled at load time, so a jq typo fails startup with the
provider named rather than breaking a request later. Adapters are applied to
`messages`-type providers and to the built-in `gemini` provider; declaring one
for another type warns at load instead of silently doing nothing.

Beyond jq itself the programs have two functions: `sha256hex(s)` returns the
lowercase hex SHA-256 of a string, and `uuid` returns a fresh random RFC 4122
version 4 id. They exist because a program that signs a request, or stamps it
with a per-request id, cannot do either in plain jq. Catalog programs speak the
same dialect.

`--gateway-http1 true` stops the transport negotiating HTTP/2, which Go does
by default against servers that offer it. Use it for a gateway that only works
over HTTP/1.1.

#### Model catalog

`--discover-models` reads the OpenAI-shaped `/models` listing, which reports
only ids. A provider that publishes more than that — display names, context
windows, which reasoning levels a model takes — can be read directly with
`--catalog-url` and `--catalog-program`: the endpoint, and the jq program that
turns its response into model objects. The field names belong to the provider,
so they stay in the plugin instead of becoming a Go enricher per provider type.

The program receives the parsed listing as its input and returns an array of
objects in the same shape a config file uses for a model — `id`, `name`,
`context_window`, `default_max_tokens`, `can_reason`, `reasoning_levels`,
`default_reasoning_effort`, `supports_attachments`, and the price fields. An
entry with no id is skipped.

```bash
provider add example --type messages --base-url "https://api.example.com" \
  --catalog-url "/v1/models" \
  --catalog-header X-Api-Version "2025-01-01" \
  --catalog-program '
    .data | map({
      id,
      name: (.display_name // .id),
      context_window: (.max_input_tokens // 0),
      default_max_tokens: (.max_tokens // 0),
      can_reason: ((.capabilities.thinking // {})["supported"] == true),
      reasoning_levels: ([.capabilities.effort // {} | to_entries[]
                          | select(.value.supported == true) | .key])})'
```

A URL beginning with a slash is joined to the provider's `--base-url`; a full
URL is fetched as given. `--catalog-method POST` sends `--catalog-body`, which
defaults to `{}` — the envelope a gateway that serves its quota over POST
typically serves its catalog over too. `--catalog-header` (repeatable) is sent
with the catalog call only, which keeps a header one listing demands off the
provider's other traffic. The provider's credential — its login token, or its
API key when it has no login — is sent as a bearer automatically, and
`--extra-header` values ride along as well.

Models the config declares are not replaced. A declared entry keeps every
field it sets and adopts the rest from the listing, so pinning one model's
default effort costs you nothing else about it:

```bash
provider add example --catalog-url "/v1/models" --catalog-program '…'
model add example/big-model --reasoning-effort medium
```

Booleans are the exception: a declaration can add a capability, not veto one,
because `false` and "not stated" are the same value in config. Delete a model
from the listing by not selecting it in the program.

The catalog is fetched at load, under the same three-second budget as model
discovery, and its program is compiled then too — a jq typo fails startup
naming the provider rather than leaving it without models. If the fetch fails,
the provider keeps whatever models it declared.

#### Pricing

Crush prices models from the catalog it ships (`catwalk`) and from the
`--price-input`, `--price-output`, `--price-cache-create`, and
`--price-cache-hit` flags on `model add`. There is no pricing endpoint to
fetch from: providers that serve a subscription often publish none at all,
and their model ids are specific to that plan.

For a subscription, `--flat-rate true` is the accurate setting: Crush then
skips per-token cost accumulation rather than reporting dollars that were
never spent. If you still want nominal figures in the UI, declare them
yourself — a plugin is Bash, so it can fetch a price list and pass the flags:

```bash
provider add example --flat-rate true --usage-url "https://api.example.com/quota"

# Prices are just configuration: fetch them at load time if you have a source.
price=$(curl -fsSL "https://example.com/prices/code-1.json" | jq -r .input)
model add example/code-1 --name "Code 1" --price-input "$price"
```

### plugins

The builtins above are the plugin format. A plugin is a Bash script that
runs at config load through the same embedded interpreter, so a provider
or an agent tool (see [tool](/plugins/tools#tool)) can be added without a Crush release.
Two directories are scanned:

- `$XDG_CONFIG_HOME/crush/plugins/` — user-wide
- `.crush/plugins/` — the working directory's project folder

Every non-hidden `*.sh` file runs in name order, along with the files one
directory down, which is where an installed repository lives. A project plugin
overrides a global one, and your own crushrc overrides both, so a plugin never
traps a project. A failing plugin fails the load, exactly like a failing
crushrc — and like a crushrc, a plugin is trusted code with your shell
privileges: review it before you install it.

For a gentler walkthrough of writing and installing plugins, see
[Plugins](/plugins).

`crush plugin` installs them from GitHub instead of by hand:

```bash
crush plugin install <author>/<repo>[@ref]   # every *.sh at the repository root
crush plugin update [<author>/<repo>[@ref]]  # one repository, or all of them
crush plugin list [--json]                   # the ref and commit each one pins
crush plugin trust <author>/<repo>           # accept edits made after installing
crush plugin uninstall <author>/<repo>
```

An install writes the scripts into `<plugins>/<author>__<repo>/` and records
the exact commit they came from in a hidden `.plugin.json` beside them, which
is what makes an update able to say which commit it moved from and to, and to
delete a plugin the repository dropped. `--project` installs into
`.crush/plugins` so a team can commit one pinned version together. Nothing is
prompted for and nothing is verified: the recorded commit URL is the thing to
read before the next load runs it. `GITHUB_TOKEN` or `GH_TOKEN` is sent when
set, which is how a private repository installs.

A provider that declares an OAuth flow is a sign-in candidate until
`crush login <id>` stores its token: it appears in the model picker but is
not treated as a configured provider, so Crush asks you to authenticate
rather than selecting it with no credential.

### model

Manage custom models and the large/small model slots. Model references use the
same `<provider>/<id>` form printed by `crush models`.

```text
Usage:
  model [command]

Available Commands:
  add       Register a custom model on an existing provider
  remove    Remove a custom model
  rm        Alias for remove
  large     Set or print the large model
  small     Set or print the small model
```

#### `model add`

Register a custom model on an existing provider. The provider has to be
declared first, with `provider add`, or it's an error. Adding a model ID that's
already registered replaces it. Model IDs use the same `<provider>/<id>` form
printed by `crush models`. Only the first slash separates the provider from the
model, so model IDs that contain slashes work as-is.

```text
Usage:
  model add <provider>/<id> [flags]

Flags:
      --name string                 display name
      --context-window int          context window in tokens
      --default-max-tokens int      default maximum output tokens
      --thinking string             always, never, or toggleable
      --supports-images bool        model accepts image input
      --price-input float           input price per 1M tokens
      --price-output float          output price per 1M tokens
      --price-cache-create float    cache-creation price per 1M tokens
      --price-cache-hit float       cache-hit price per 1M tokens
      --reasoning-effort string     low, medium, or high
      --reasoning-level string      a selectable reasoning tier (repeatable)
      --max-attachments int         maximum attachments per request
```

`--reasoning-level` lists the reasoning tiers a model offers, so several tiers
of one model show up as a single entry in the model picker.

In `crush.json`, `--supports-images` is `capabilities.vision`, the price flags
live under `pricing` (`input`, `output`, `cache_create`, `cache_hit`), and
`--thinking`, `--reasoning-effort`, and `--reasoning-level` live under
`reasoning` (`thinking`, `default_effort_level`, `effort_levels`).

#### `model remove`

Remove a custom model from its provider.

```text
Usage:
  model remove <provider>/<id>
  model rm <provider>/<id>
```

#### `model large`, `model small`

Set the large or small model slot. `large` is the main coding model; `small`
handles lighter background work, such as naming sessions. With no model
argument, print the current selection as `<provider>/<id>`, which you can use
in `$(model large)`.

```text
Usage:
  model large [<provider>/<id>] [flags]
  model small [<provider>/<id>] [flags]

Flags:
      --think                       enable thinking mode
      --reasoning-effort string     low, medium, or high
      --max-tokens int              maximum output tokens
      --temperature float           sampling temperature
      --top-p float                 top-p sampling (0–1)
      --top-k int                   top-k sampling
      --frequency-penalty float     frequency penalty
      --presence-penalty float      presence penalty
      --provider-options JSON       merge a provider-specific JSON object
```

```bash
model large openai/gpt-4o --think
echo "coding with: $(model large)"   # prints: openai/gpt-4o
```

