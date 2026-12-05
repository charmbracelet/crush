# Config

> [!NOTE]
> This document was designed for both humans and agents.

> [!TIP]
>
> Crush can configure itself via a builtin config skill. That is to say,
> can generally just tell Crush want you want to configure using natural
> language.
>
> If you're migrating from the old JSON format, you can also ask Crush to
> convert the config for you.

Crush is configured with Bash via a set of Crush-specific builtin commands. By
default, global config lives at `~/.config/crush/crushrc` on Unix-like systems
and `%USERPROFILE%\.config\crush\crushrc` on Windows. It works like a `.bashrc`:
it runs when Crush starts and configures the agent.

```bash
# Add Ollama.
provider add ollama --type ollama --base-url "http://localhost:11434/v1"

# Register a model on Ollama.
model add ollama/llama3.3 --name "Llama 3.3" --context-window 128000

# Auto-approve some tools.
permissions allow view edit

# Add an MCP server
mcp add github \
  --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GITHUB_TOKEN"
```

Since it’s Bash, so you can use logic, `source` other files, and so on. It’s
really handy.

```bash
# Change config based on the machine you're on.
if [[ $HOSTNAME == "babysquid" ]]; then
    option skill-path "$HOME/squid-skills"
fi

# Load some extra config
source "$XDG_CONFIG_HOME/squid-config.sh"

# Get API keys from your password manager.
provider add my-secret-provider \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --api-key "$(op read my-secret-key)"
```

## Why Bash?

Two reasons:

1. Crush ships with a first-class Bash interpreter, so we get the logic for
   free.
2. Ultimately, Crush needs to be able to configure itself, and command-based
   config allows both users and the agent to use the same tools.

## What about JSON?

JSON is still supported but is deprecated and, while it's supported, it won't
be receiving new features. For more see [Legacy JSON](#legacy-json).

## Config versioning

Not breaking the config API is really important to us! That said, you can
target specific Crush versions with `$CRUSH_VERSION`:

```bash
if [[ $CRUSH_VERSION == "0.85.*" ]]; then
    option debug true
fi
```

## Security

Just like `crush.json`, `crushrc` is a trusted file. Guard it carefully and
don't download random configs without reading them first.

## Where config lives

Crush looks for config in the following places, with lower numbers taking
precedence:

| Priority | Unix-like                        | Windows                           |
| -------- | -------------------------------- | --------------------------------- |
| 1        | `./.crushrc`                     | `.\.crushrc`                      |
| 2        | `./crushrc`                      | `.\crushrc`                       |
| 3        | `$XDG_CONFIG_HOME/crush/crushrc` | `%XDG_CONFIG_HOME%\crush\crushrc` |

Legacy JSON uses `.crush.json` / `crush.json` in the same directories as the
above. Everything found is merged, with project settings overriding global ones
and `crushrc` overriding JSON in the same directory. If a folder has both, they
merge and Crush logs a warning.

Data directories (`~/.local/share/crush` on Unix-like systems and
`%LOCALAPPDATA%\crush` on Windows) contain machine-owned JSON state. Crush does
not discover or execute a `crushrc` from those locations.

> [!NOTE]
> Crush also stores state data in `$XDG_DATA_HOME/crush`
> (`%LOCALAPPDATA%\crush` on Windows). This is application state, and should
> not be edited by hand.

### Starting clean

`crush --clean` starts Crush without reading any of the above: no system,
global, or project config, no plugins, skills, context files such as
`AGENTS.md`, or custom commands, and no saved sessions. Crush keeps its config
and data in a scratch directory for that run, so onboarding and anything else
it saves are discarded when it exits, and it writes nothing into the project.
You stay signed in: the API keys and logins you saved are carried over, and a
login Crush renews is saved back so your other sessions keep working. A login
to a provider that a plugin adds needs that plugin's provider, so when you have
one Crush runs your global plugins once at startup to find it, and uses
nothing else they set. API keys and credentials from the environment still
work, and `.gitignore` and `.crushignore` files still hide what they hide.
`--clean` can't be combined with `--data-dir`, `--host`, `--session`, or
`--continue`.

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
  router        Route prompts to models with a classifier
  widget        Manage text drawn in the TUI
  schedule      Manage jobs run on a timer
  palette       Manage command palette entries
  permissions   Configure tool permissions
  auto_mode     Configure the auto permission mode's classifier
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

Add a provider, or update an existing provider with the same ID.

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
it), `headers` to set, `drop_headers` to remove, and `body` to replace:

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
provider named rather than breaking a request later. Adapters are attached to
`google`- and `anthropic`-type providers today; declaring one for another type
warns at load instead of silently doing nothing.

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
runs at config load through the same embedded interpreter, so a provider, an
agent tool (see [tool](#tool)), or a widget, scheduled job, or command palette
entry (see [widget](#widget), [schedule](#schedule), and [palette](#palette))
can be added without a Crush release. Two directories are scanned:

- `$XDG_CONFIG_HOME/crush/plugins/` — user-wide
- `.crush/plugins/` — the working directory's project folder

Every non-hidden `*.sh` file runs in name order, along with the files one
directory down, which is where an installed repository lives. A project plugin
overrides a global one, and your own crushrc overrides both, so a plugin never
traps a project. Your global config loads before the plugins, so a plugin can
override it, except for tools, widgets, schedules, and palette commands: their
global settings apply after the plugins. A failing plugin fails the load,
exactly like a failing crushrc — and like a crushrc, a plugin is trusted code
with your shell privileges: review it before you install it.

For a gentler walkthrough of writing and installing plugins, see
[docs/plugins](../plugins/01-index.md).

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

Register a custom model on an existing provider.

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

#### `model remove`

Remove a custom model from its provider.

```text
Usage:
  model remove <provider>/<id>
  model rm <provider>/<id>
```

#### `model large`, `model small`

Set the large or small model slot. With no model argument, print the current
selection.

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

### mcp

Manage Model Context Protocol servers.

```text
Usage:
  mcp [command]

Available Commands:
  add       Add or update an MCP server
  remove    Remove an MCP server
  rm        Alias for remove
```

#### `mcp add`

Add an MCP server, or update an existing server with the same name.

```text
Usage:
  mcp add <name> [flags]

Flags:
      --type string              stdio, sse, or http (default "stdio")
      --command string           executable for stdio servers
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --url string               URL for HTTP/SSE servers
      --header key value         HTTP header (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --disabled-tools string       deny a server tool (repeatable)
      --enabled-tools string        allow only these server tools (repeatable)
      --oauth bool                  enable OAuth 2.1 flow (HTTP only)
      --oauth-client-id string      pre-registered OAuth client ID
      --oauth-client-secret string  pre-registered OAuth client secret
      --oauth-callback-port int     fixed localhost port for the OAuth callback
```

```bash
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"
```

As with providers, a header whose value resolves to the empty string is
dropped from the outgoing request.

#### `mcp remove`

Remove an MCP server.

```text
Usage:
  mcp remove <name>
  mcp rm <name>
```

### lsp

Manage language servers.

```text
Usage:
  lsp [command]

Available Commands:
  add       Add or update a language server
  remove    Remove a language server
  rm        Alias for remove
```

#### `lsp add`

Add a language server, or update an existing server with the same name.

```text
Usage:
  lsp add <name> --command <command> [flags]

Flags:
      --args string              command argument (repeatable)
      --env key value            environment variable (repeatable)
      --filetypes string         file type to attach to (repeatable)
      --root-markers string      root marker file (repeatable)
      --timeout int              startup timeout in seconds
      --disabled bool            disable without removing
      --init-options JSON        initialization options
      --options JSON             server settings
```

```bash
lsp add go --command gopls --env GOPATH "$HOME/go"
```

#### `lsp remove`

Remove a language server.

```text
Usage:
  lsp remove <name>
  lsp rm <name>
```

### hook

Manage hooks. See the [hooks docs](../hooks/) for what they can do and how
they run.

```text
Usage:
  hook [command]

Available Commands:
  add       Add a hook to an event
  remove    Remove a named hook, or clear an event
  rm        Alias for remove
```

#### `hook add`

Add a shell command that runs when the given hook event fires.

```text
Usage:
  hook add <event> --command <command> [flags]

Flags:
      --command string           shell command to run (required)
      --name string              name used for later removal
      --matcher string           regex tested against the tool name
      --timeout int              timeout in seconds (default 30)
```

```bash
hook add PreToolUse --matcher "^bash$" \
  --command "./hooks/no-haskell.sh" --name no-haskell
```

#### `hook remove`

Remove hooks from an event. Without `--name`, remove every hook for the event.

```text
Usage:
  hook remove <event> [--name <name>]
  hook rm <event> [--name <name>]

Flags:
      --name string              remove hooks with this name
```

### router

A router picks the model for every step of the agent loop. A cheap
**classifier** model reads the prompt (and, after the first step, a summary of
the latest step: what was said, which tools ran, what they returned) and
answers with one of the router's **routes**; the next step then runs on that
route's model. A single prompt can therefore explore on a cheap model and
implement on a strong one. An active router takes the place of the large model;
selecting a regular large model (or `crush run --model`) turns it off.
Routers can also be created, edited, and activated in the TUI: open the
command palette and choose **Routers**, or pick one from the **Routers**
group in **Switch Model**.

```text
Usage:
  router [command]

Available Commands:
  add       Add or update a router
  route     Add or replace a route on a router
  remove    Remove a router or one of its routes
  rm        Alias for remove
  use       Activate a router
```

```bash
router add auto --classifier anthropic/claude-haiku-4-5 --default simple
router route auto simple anthropic/claude-haiku-4-5 \
  --description "Questions, small edits, explanations"
router route auto complex anthropic/claude-opus-4-1 \
  --description "Multi-file changes, refactors, debugging"
router use auto
```

#### `router add`

```text
Usage:
  router add <name> --classifier <provider>/<id> [flags]

Flags:
      --classifier provider/id   model that classifies each step (required)
      --default string           route used when classification fails (default: first route)
      --instructions string      extra guidance appended to the classifier prompt
      --timeout int              classifier timeout in seconds (default 10)
```

#### `router route`

```text
Usage:
  router route <name> <route> <provider>/<id> --description <text>
```

#### `router remove`, `router use`

```text
Usage:
  router remove <name> [<route>]
  router use <name>
  router use --none
```

Routing never fails a turn. If the classifier errors, times out, or answers
with something that isn't a route, the first step uses the default route and
later steps keep the model they were on; if a route's model is unavailable,
the default route is used, then the large model. When a
session nears a route model's context window, the route with the largest
window is used instead. Sub-agents, titles, and summaries keep using the
large and small models.

Keep in mind that every step costs one extra (small) classifier call, which
is added to the session cost, and that switching models between steps
defeats provider prompt caching. Write route descriptions about the kind of
step ("reading and searching", "writing new code"), not the whole task.

The classifier can also be [TypeSafe's Jev](https://docs.typesafe.ai), a
model built for structured decisions. Add it as a `typesafe` provider; it
answers a single Choice question over your routes, so there's no text to
parse. Jev can't chat, so it only appears in the router editor's picker.

```bash
provider add typesafe --type typesafe \
  --base-url "https://api.typesafe.ai/v1" --api-key '$TYPESAFE_API_KEY'
model add typesafe/jev-latest --name "Jev"
router add auto --classifier typesafe/jev-latest
```

### permissions

Configure tool permissions. `allow` skips approval prompts; `deny` hides tools
from the agent entirely.

```text
Usage:
  permissions [command]

Available Commands:
  allow     Allow tools without prompting
  deny      Hide tools from the agent
```

#### `permissions allow`

Allow one or more tools to run without prompting.

```text
Usage:
  permissions allow <tool> [<tool> ...]
```

#### `permissions deny`

Hide one or more tools from the agent so they cannot be called.

```text
Usage:
  permissions deny <tool> [<tool> ...]
```

```bash
permissions allow view ls grep edit
permissions deny bash
```

### auto_mode

Configure the classifier behind the `auto` permission mode: the one that
decides each command the cheaper rules leave open and asks you only when it is
unsure. There is no enable flag, because the permission mode is already the
switch — `auto_mode on` sets the start mode to `auto`, and `auto_mode off`
clears it back to asking. The rest tunes how it decides, and none of it
matters until a session actually runs in auto mode.

```text
Usage:
  auto_mode on|off
  auto_mode model <provider>/<id>
  auto_mode max-tokens <n>
  auto_mode timeout <seconds>
  auto_mode fail-open [true|false]
  auto_mode environment "<prose>"
  auto_mode prompt stage1|stage2 <file>
  auto_mode transcript-max-chars <n>
  auto_mode max-consecutive-denials <n>
  auto_mode max-total-denials <n>
```

- `model` names the grading model as `provider/id`, and should be a cheap
  model: it runs before every command that needs deciding. The model picker
  reaches the same setting: press Tab until the Auto Mode slot is selected and
  choose a model there, which is the easier way when the provider's catalog is
  already open. Without any selection auto mode runs rules-only, so obvious
  cases are settled and anything ambiguous is asked about.
- `environment` appends one line describing what you trust (repos, domains,
  buckets). Repeat it once per system; the lines are given to the classifier
  as context.
- `fail-open` allows when the classifier errors instead of asking. It defaults
  to false, since allowing on a crash is the direction that surprises people.
- `max-consecutive-denials` and `max-total-denials` pause the classifier once
  exceeded, so a stuck agent falls back to asking rather than grinding.

```bash
auto_mode on
auto_mode model local-llama/gemma4-e4b
auto_mode timeout 30
auto_mode environment "prod deploys go through the release repo only"
```

### tool

Manage custom agent tools: tools the model can call whose implementation is a
shell command. This is how a plugin ships a tool, the same way it ships a
provider.

```text
Usage:
  tool [command]

Available Commands:
  add       Add or update a tool
  remove    Remove a tool
  rm        Alias for remove
```

#### `tool add`

```text
Usage:
  tool add <name> --description <text> --command <command> [flags]

Flags:
      --description string       what the tool does, shown to the model (required)
      --command string           shell command run on every call (required
                                 unless every action has its own)
      --param NAME DESC          a string parameter (repeatable)
      --schema JSON              a full JSON Schema object instead of --param
      --required string          a parameter the model must supply (repeatable)
      --timeout int              timeout in seconds (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --skip-permission bool     run calls without asking
      --title TEMPLATE           name a call is shown with in the chat
      --summary TEMPLATE         one-line description a call is shown with
      --disabled bool            hide the tool from agents
```

```bash
tool add jira_search \
  --description "Search Jira issues with a JQL query" \
  --param jql "The JQL query" --required jql \
  --command 'curl -fsS -G -H "Authorization: Bearer $JIRA_TOKEN" \
    --data-urlencode "jql=$jql" https://jira.example.com/rest/api/2/search'
```

When the agent calls the tool:

- The command runs in the embedded shell, in the project directory. Every
  declared parameter is a shell variable of the same name (`$jql`), empty when
  the model leaves it out. Values are quoted, so input is never run as code.
  The raw JSON input is also on stdin.
- The environment carries `CRUSH_TOOL_NAME`, `CRUSH_TOOL_ACTION` (with
  actions), `CRUSH_TOOL_INPUT` (the JSON), `CRUSH_SESSION_ID`,
  `CRUSH_PROJECT_DIR`, `CRUSH_VERSION`, and, when a plugin declared it,
  `CRUSH_PLUGIN_FILE` and `CRUSH_PLUGIN_DIR`.
- Stdout is the result. A non-zero exit is reported to the model as an error
  with the exit code, stderr, and stdout. A call past its timeout is stopped.
- Calls ask for permission, like an MCP tool, unless the tool or action says
  `--skip-permission true`. `permissions allow <name>` pre-approves the whole
  tool, `permissions allow <name>:<action>` one action, and
  `permissions deny <name>` hides it. PreToolUse hooks run for it like any
  other tool.
- The permission prompt leads with the call's title and summary (see below)
  and the action's description, then lists the parameters, full values
  included, and the command that will run. "Allow for Session" approves that
  one action for the rest of the session, not the whole tool.
- Only the coder agent gets custom tools; the read-only task and plan agents
  do not.

Parameter names must be lowercase shell identifiers. Each `--schema` property
must be an object named like `^[a-zA-Z0-9_.-]{1,64}$`, and its `type`, if set,
a JSON Schema type. A tool name must match `^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`,
must not be a built-in tool's, and must not start with `mcp_`. A broken
declaration fails the load, naming the tool. A later config can tweak a
plugin's tool (`tool add jira_search --timeout 120`) or turn it off
(`--disabled true`) without repeating it. Such settings for a tool nothing
declares, say after its plugin is removed, are ignored with a warning.

#### `tool action`

Give a tool named operations. The model picks one with an `action`
parameter, and Crush writes the list of actions and their parameters into the
tool's description, so one tool can cover a whole CLI. Each action has its
own command and its own permission: reads can skip the prompt while writes
still ask.

```text
Usage:
  tool action <tool> <action> --description <text> [flags]

Flags:
      --description string       what the action does (required)
      --command string           shell command for this action (default: the
                                 tool's command, with $action set)
      --param NAME DESC          a parameter only this action uses (repeatable)
      --required string          a parameter this action needs (repeatable)
      --skip-permission bool     run this action without asking
      --title TEMPLATE           overrides the tool's --title for this action
      --summary TEMPLATE         overrides the tool's --summary for this action
```

```bash
tool add GitHub --description "Work with GitHub through the gh CLI" \
  --param repo "OWNER/REPO; defaults to the project's repository"

tool action GitHub pr_view --description "Show a pull request" \
  --param number "Pull request number" --required number \
  --skip-permission true \
  --command 'gh pr view "$number" ${repo:+-R "$repo"}'

tool action GitHub pr_comment --description "Comment on a pull request" \
  --param number "Pull request number" --required number \
  --param body "The comment" --required body \
  --command 'printf "%s" "$body" | gh pr comment "$number" ${repo:+-R "$repo"} -F -'
```

The tool's own `--param`s are shared by every action. A plugin is trusted
code already, so skipping a prompt grants it nothing new; to overrule a
plugin, re-declare the action in your crushrc with `--skip-permission false`.

#### How calls look in the chat

By default a call shows the tool's name and its raw JSON input. `--title` and
`--summary` replace that with a name and a one-line description built from the
call's parameters, using Go [text/template](https://pkg.go.dev/text/template)
syntax. Every declared parameter is available as `.name`, as an empty string
when the call left it out, and `plural COUNT DEFAULT WORD` renders "1 pull
request" or "5 pull requests", using `DEFAULT` when the count is empty, and
`truncate N TEXT` shortens text to one line of at most `N` characters for
previews like a comment body:

```bash
tool action GitHub pr_list --description "List pull requests" \
  --title 'List PRs' \
  --summary 'Latest {{plural .limit 20 "pull request"}}{{with .repo}} in {{.}}{{end}}' \
  ...
```

A call to `{"action":"pr_list","limit":"1","repo":"charmbracelet/crush"}` then
shows as **List PRs** · Latest 1 pull request in charmbracelet/crush. A
template that does not parse fails the load. While the input is still
streaming, or when nothing is declared, the call renders the default way.

#### `tool remove`

Remove a tool declared earlier in the same file. To turn off a tool another
file declares, use `tool add <name> --disabled true` or `permissions deny`.

```text
Usage:
  tool remove <name>
  tool rm <name>
```

### widget

Manage widgets: text a plugin draws in the TUI, still, animated by frames, or
refreshed from a command. See [Widgets](../plugins/06-widgets.md) for a
walkthrough.

```text
Usage:
  widget [command]

Available Commands:
  add       Add or update a widget
  frame     Add a frame to a widget
  remove    Remove a widget
  rm        Alias for remove
```

#### `widget add`

```text
Usage:
  widget add <name> [flags]

Flags:
      --slot string              where the widget is drawn (default above-prompt)
      --align string             left, center, or right (default left)
      --color string             a hex code, an ANSI index (0-255), or a
                                 Charmtone name
      --command string           shell command whose output becomes the text
      --every duration           run the command again this often, at least 1s
                                 (default: run it once)
      --timeout int              timeout in seconds for one run (default 10)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            hide the widget
```

```bash
widget add clock --align right --color Squid \
  --command 'date +%H:%M' --every 30s
```

- `above-prompt`, the strip between the chat and the prompt editor, is the
  only slot for now. Widgets show there on the landing screen and in a chat,
  stacked in name order, each as tall as its tallest frame so an animation
  never shifts the layout. One that would leave the pane above it fewer than 5
  rows is left out, and all of them hide while an inline editor, like the
  agent's questions or the plan handoff, holds the prompt area.
- `--align` moves the widget as one block, so ASCII art keeps its shape.
  Lines wider than the slot are cut, not wrapped. A color that isn't
  recognized is ignored.
- The command runs as soon as the landing screen or a chat shows, then every
  `--every`. Its output, cut to 20 lines, replaces the frames, and empty
  output hides the widget. A run that fails or times out keeps the last text
  and logs a warning.

#### `widget frame`

Add a frame to a widget, creating the widget if needed. Frames show in turn,
each for its duration, and loop, so several make an animation. Animations
pause while the terminal reports that its window isn't focused.

```text
Usage:
  widget frame <name> [flags]

Flags:
      --text string              the frame's text (default: read from stdin)
      --duration duration        how long the frame shows (default 1s)
      --color string             text color of this frame (default: the
                                 widget's)
```

```bash
widget frame face --duration 2s <<'EOF'
(o o)
 ---
EOF
widget frame face --duration 150ms --text $'(- -)\n ---'
```

Without `--text`, the frame is stdin, so a quoted here-document passes ASCII
art untouched; the newline that ends it is dropped. Frames from different
config files add up rather than replace each other.

#### `widget remove`

Remove a widget declared earlier in the same file. To turn off a widget
another file declares, use `widget add <name> --disabled true`.

```text
Usage:
  widget remove <name>
  widget rm <name>
```

### schedule

Manage jobs the TUI runs while it's open, on an interval or a cron schedule.
See [Schedules](../plugins/07-schedules.md) for a walkthrough.

```text
Usage:
  schedule [command]

Available Commands:
  add       Add or update a scheduled job
  remove    Remove a scheduled job
  rm        Alias for remove
```

#### `schedule add`

```text
Usage:
  schedule add <name> [flags]

Flags:
      --every duration           run at this interval, at least 1m
      --cron string              run whenever this cron expression matches
      --command string           shell command to run
      --prompt string            prompt sent to the agent, expanded when the
                                 job runs
      --timeout int              timeout in seconds for one run (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            stop the job from running
```

```bash
schedule add standup --cron "0 9 * * mon-fri" \
  --command 'git fetch --quiet' \
  --prompt 'Summarize the commits on origin/main since yesterday:

$(git log --oneline --since=yesterday origin/main)'
```

- A job needs exactly one of `--every` and `--cron`, and a `--command`, a
  `--prompt`, or both. With both, the prompt is only sent if the command
  succeeds.
- `--cron` takes five fields, `minute hour day-of-month month day-of-week`,
  matched in local time. Each is a comma-separated list of `*`, a value, or a
  range, each with an optional step (`*/15`, `9-17/2`). Months and weekdays
  take names (`jan`, `mon-fri`), Sunday is `0` or `7`, and when both day
  fields are restricted, either may match. `@hourly`, `@daily`, `@midnight`,
  `@weekly`, `@monthly`, `@yearly`, and `@annually` stand in for whole
  expressions. A cron expression that never matches fails the load.
- The first run comes after the first interval or at the next cron match,
  never at startup. A run still going when the next one is due makes that one
  skip, and runs missed while Crush was closed aren't made up. A job that came
  due while the computer slept runs once, within about a minute of waking. A
  run that fails or times out shows in the status bar.
- Every prompt is a real agent turn and costs tokens like one you type.

#### `schedule remove`

Remove a job declared earlier in the same file. To turn off a job another
file declares, use `schedule add <name> --disabled true`.

```text
Usage:
  schedule remove <name>
  schedule rm <name>
```

### palette

Manage command palette entries that run a shell command, send the agent a
prompt, or both, after asking for their parameters. See [Palette
Commands](../plugins/08-palette-commands.md) for a walkthrough.

```text
Usage:
  palette [command]

Available Commands:
  add       Add or update a palette command
  remove    Remove a palette command
  rm        Alias for remove
```

#### `palette add`

```text
Usage:
  palette add <name> [flags]

Flags:
      --title string             name shown in the palette (default: <name>)
      --description string       shown beside the name
      --command string           shell command to run
      --prompt string            prompt sent to the agent, expanded once the
                                 command succeeds
      --param NAME DESC          a parameter asked for before it runs
                                 (repeatable)
      --required string          a parameter that can't be left empty
                                 (repeatable)
      --timeout int              timeout in seconds for one run (default 60)
      --env KEY VALUE            extra environment for the command (repeatable)
      --disabled bool            hide the command from the palette
```

```bash
palette add review-pr --title "Review a pull request" \
  --param number "Pull request number" --required number \
  --param focus "Anything to focus on" \
  --command 'gh pr view "$number" > /dev/null' \
  --prompt 'Review pull request #$number${focus:+, focusing on $focus}:

$(gh pr diff "$number")'
```

- The entry is in the command palette's User list (`ctrl+p`, then `tab`),
  under its title. Picking it opens a dialog for its parameters, the required
  ones first; without parameters, it runs right away.
- Every parameter is a shell variable of the same name for the command and
  the prompt, empty when left blank. Values are quoted, so input is never run
  as code. Parameter names must be lowercase shell identifiers, and every
  `--required` one must be declared.
- An entry still running isn't started again. A run that fails or times out
  shows in the status bar.

#### `palette remove`

Remove an entry declared earlier in the same file. To hide an entry another
file declares, use `palette add <name> --disabled true`.

```text
Usage:
  palette remove <name>
  palette rm <name>
```

### plugin jobs

Widget commands, schedules, and palette commands run as jobs in the TUI. See
[Plugin Jobs](../plugins/09-jobs.md) for a walkthrough.

- A job runs in the embedded shell, in the project directory, as trusted code
  without a permission prompt. Stdin is empty. Only a widget's output is used.
- The environment carries `CRUSH_TRIGGER` (`widget`, `schedule`, or
  `palette`), `CRUSH_TRIGGER_NAME`, `CRUSH_SESSION_ID` (empty on the landing
  screen), `CRUSH_PROJECT_DIR`, `CRUSH_VERSION`, the `--env` extras, and
  `CRUSH_PLUGIN_FILE` and `CRUSH_PLUGIN_DIR`, the script that declared the
  code being run: the command sees the one that set `--command`, and the
  prompt's `$(...)` the one that set `--prompt`, falling back to the
  command's.
- `--prompt` is expanded like the body of an unquoted here-document once the
  command succeeds, so single-quote it in a crushrc. Parameters, `$VARS`, and
  `$(commands)` expand, `\$` is a literal dollar sign, and backticks stay
  literal. A prompt that expands to nothing isn't sent. Prompts go to the
  session on screen, or a new one from the landing screen, and queue behind a
  busy agent.

Inside a job, a `crush` builtin calls back into Crush. TEXT is the arguments
or, without any, stdin, so `git diff | crush prompt` works:

```text
Usage:
  crush prompt [TEXT...]
  crush notify [--info|--success|--warn|--error] [--] [TEXT...]
  crush widget NAME [TEXT...]
  crush widget NAME --clear
```

`prompt` sends TEXT to the agent, except from a widget's command, where it's
ignored and logged since a widget may refresh every second. `notify` shows
TEXT in the status bar, and `widget` sets a declared widget's text until
`--clear` hands it back to its frames; calls for a name no widget declares are
ignored. Calls are applied in order when the job ends, followed by its
`--prompt`; calls made by a background command after the job ends are lost.
Empty prompts and notifications are ignored. Outside a job (the `bash` tool,
hooks, custom tools) and for any other arguments, `crush` runs the real
`crush` program.

Widget, schedule, and palette command names must match
`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`. A broken declaration fails the load,
naming the entry. A later config can tweak a plugin's entry with only the
flags it names (`schedule add standup --every 2h --cron ""`,
`widget add heartbit --disabled true`), but frames and `--required` add up
rather than replace. Such settings for an entry nothing declares, say after
its plugin is removed, are ignored with a warning. In client/server mode, jobs
run in the TUI but the config comes from the server, so both need a version
with these builtins.

### option

Configure general Crush behavior, paths, attribution, and the terminal UI.
Boolean values are optional and default to `true`.

```text
Usage:
  option <key> [value]
  option [command]

Available Commands:
  reset     Clear every value from a list option
  ui        Configure terminal UI behavior

Boolean Keys:
  debug                          enable debug logging
  debug-lsp                      enable LSP debug logging
  auto-lsp                       automatically configure language servers
  progress                       show progress indicators
  pinentry-integrated            render GPG passphrase prompts as a native
                                 Crush dialog instead of an external
                                 pinentry program; never modifies GPG or
                                 git configuration (default true)
  cache-warming                  keep the prompt cache warm during long tool
                                 runs (default false)
  metrics                        send anonymous usage metrics
  auto-summarize                 automatically summarize long conversations
  provider-auto-update           update the provider catalog automatically
  default-providers              include built-in providers
  subagents                      let agents start subagents (agent,
                                 agent_dispatch, agentic_fetch)
  attribution-generated-with     add the Generated with Crush line

String Keys:
  data-directory string            directory for project data and state
  initialize-as string             context filename created by crush init
  notifications string             notification style: auto, native, osc, bell,
                                   or disabled
  coreutils string                 core utilities used by shell commands:
                                   turtle, system, auto, or off (default auto)
  default-mode string              mode Crush starts in: normal, yolo,
                                   sysadmin, or plan (default normal)
  attribution-trailer-style string attribution trailer: none, co-authored-by,
                                   or assisted-by

Integer Keys:
  request-timeout int              seconds before an LLM request is aborted;
                                   streaming responses are only aborted after
                                   this much inactivity between tokens, while
                                   the wait for the first token gets at least
                                   five minutes; 0 waits forever
                                   (default 60)
  max-background-jobs int          background shell jobs allowed to run at
                                   once; finished jobs never count against it
                                   (default 50)
  pinentry-cache-timeout int       seconds Crush keeps an entered GPG
                                   passphrase in memory so repeated signing
                                   does not re-prompt; 0 disables it
                                   (default 0)
  cache-warming-interval int       seconds a tool runs before each cache
                                   warming request (default 240)
  auto-summarize-threshold int     percentage of the context window that may
                                   fill before the conversation is
                                   summarized, 1 to 99 (default: 20k tokens
                                   left on windows over 200k, otherwise 80)

List Keys:
  context-path string             append a project context path
  global-context-path string      append a global context path
  skill-path string               append a skill directory
  global-skill-path string        replace the default global skill
                                  directories (repeatable)
  disable-skill string            hide a skill from the agent
```

```bash
option progress false
option skill-path ./skills
option attribution-trailer-style assisted-by
```

#### `option coreutils`

Select which implementation of the Unix core utilities Crush's shell runs
for commands like `ls`, `find`, or `sed`.

- `turtle`: always run
  [`charm.land/turtle`](https://github.com/charmbracelet/turtle)'s
  implementations.
- `system`: prefer the system utilities found in PATH, falling back to
  Turtle when one is missing.
- `auto` (default): Turtle on Windows, the system utilities elsewhere.
- `off`: skip the coreutils middleware entirely, so every core utility
  resolves through the host system.

```bash
option coreutils turtle
```

The setting applies to the agent's bash tool, `!` commands, and hooks. A
`crushrc` itself always runs with Turtle while its own configuration is
being read.

#### `option default-mode`

Select the mode Crush starts in.

- `normal` (default): ask before running anything that needs permission.
- `auto`: a safety classifier decides each command the cheaper rules leave
  open. Obvious reads and edits run, obvious damage is refused, and you are
  asked only when it is unsure.
- `yolo`: skip permission prompts; dangerous commands stay blocked. Same as
  `-y`.
- `sysadmin`: skip permission prompts and allow dangerous commands too.
  Same as `-yy`.
- `plan`: start with the planning agent. New sessions start in plan mode
  too.

```bash
option default-mode plan
```

The `-y` and `-yy` flags take precedence over the configured mode, and
`--normal` brings back permission prompts for one launch when the configured
mode is `yolo` or `sysadmin`. The configured mode only shapes interactive
sessions: `crush run` always codes, and skips the dangerous command block
list only when `-yy` is given. In client/server mode a project the server
already has open keeps the mode it is running in.

#### `option reset`

Clear every value previously added to a list option. Values added after the
reset are kept.

```text
Usage:
  option reset <key>

Available Keys:
  context-path          clear project context paths
  global-context-path   clear global context paths
  skill-path            clear additional skill directories
  global-skill-path     restore the default global skill directories
  disable-skill         clear disabled skill names
```

#### Environment variables

Variables you `export` in a `crushrc` are set in Crush's environment when it
starts, the same as the `env` object in `crush.json`. Only variables the
script exports or changes count; the environment Crush inherited is left
alone.

```bash
export AWS_PROFILE=work
```

Anything a sourced script exports comes along too. To override it, export
again after the `source`; the last assignment wins, as in any shell.


#### `option prompt`

Replace one of Crush's built-in prompts with your own file.

```text
Usage:
  option prompt <name> <path>

Available Names:
  coder        the main agent's system prompt
  task         the sub-agent's system prompt
  plan         the planning agent's system prompt
  summary      the instructions used to compact a long conversation
  title        the instructions used to name a session
  initialize   the instructions used by crush init
```

```bash
option prompt coder ~/.config/crush/prompts/coder.md.tpl
option prompt summary ~/.config/crush/prompts/summary.md
```

Paths go through the shell, so `~` and `$VARS` work. A relative path is
resolved against the directory of the config file that sets it. So
`option prompt coder .crush/coder.md.tpl` in a project's `crushrc` finds the
project's file, and `option prompt summary prompts/summary.md` in your global
`~/.config/crush/crushrc` finds `~/.config/crush/prompts/summary.md` from every
project. Both hold when Crush starts with `--cwd` or runs on a server.

Overrides layer like every other option: one in your global
`~/.config/crush/crushrc` applies everywhere, and a project config replaces
it name by name. Overriding `coder` in a project leaves a global `summary`
override in place.

In `crush.json`, the same settings live under `options.prompts`:

```json
{
  "options": {
    "prompts": {
      "coder": "~/.config/crush/prompts/coder.md.tpl",
      "summary": ".crush/summary.md"
    }
  }
}
```

For a single run, pass `--prompt name=path`. It can be repeated, wins over
any configured override, and resolves relative paths against the directory
you ran the command from:

```bash
crush --prompt coder=./terse-coder.md.tpl
crush run --prompt summary=./summary.md "tidy up the changelog"
```

When Crush runs through a server, every session in a directory shares one
workspace, so `--prompt` only applies to the session that opens it. A later
`--prompt` asking for different prompts fails rather than being ignored; close
the other sessions in that directory first.

Start from the prompt you are replacing rather than a blank file:
[coder][coder], [task][task], [plan][plan], [summary][summary], [title][title],
[initialize][initialize]. They all live in
[`internal/agent/templates`](https://github.com/charmbracelet/crush/tree/main/internal/agent/templates).

[coder]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/coder.md.tpl
[task]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/task.md.tpl
[plan]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/plan.md.tpl
[summary]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/summary.md
[title]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/title.md
[initialize]: https://github.com/charmbracelet/crush/blob/main/internal/agent/templates/initialize.md.tpl

The `coder`, `task`, `plan`, and `initialize` prompts are Go templates. Your file
replaces the built-in one completely, so anything the built-in asked for is gone
unless you ask for it too. That includes the pieces you probably want:

```text
{{.AvailSkillXML}}        available skills
{{.WorkingDir}}           where Crush is running
{{.Platform}}             the host OS
{{.GitStatus}}            branch, status, and recent commits
```

Context files and language servers are lists rather than text, so pasting
`{{.ContextFiles}}` or `{{.Config.LSP}}` as-is prints raw Go data. Use the
blocks the built-in `coder` prompt uses instead. For AGENTS.md and friends from
the project (use `.GlobalContextFiles` for the ones from your global config):

```text
{{range .ContextFiles}}
<file path="{{.Path}}">
{{.Content}}
</file>
{{end}}
```

And to mention LSP diagnostics only when a language server is configured:

```text
{{if .Config.LSP}}
Diagnostics (lint/typecheck) are included in tool output.
{{end}}
```

A name that is not on the list above, a file that cannot be read, and a
template Crush cannot parse all fail at startup rather than mid-conversation.

#### `option ui`

Configure terminal UI presentation and completion-list limits.

```text
Usage:
  option ui <key> <value>

Available Keys:
  compact bool                  use the compact chat layout
  diff unified|split            choose unified or side-by-side diffs
  transparent bool              use the terminal background
  mouse bool                    enable terminal mouse capture for clicks,
                                selection, and scrolling in the TUI (default
                                true); disable to let the terminal emulator
                                or tmux handle text selection and copy/paste
  nerd-fonts bool               override Nerd Font glyph detection: true
                                forces glyphs on, false forces them off, and
                                unset keeps automatic detection (the NERDFONT
                                environment variable wins when both are set);
                                detection checks fonts on this machine, so
                                set it when running over SSH or when a Nerd
                                Font is installed but not used by the terminal
  images bool                   show pictures the agent views and previews
                                of images attached to the prompt (default
                                true); terminals without graphics get
                                colored half blocks
  key-glyphs bool                show ctrl, alt, and shift as glyphs (⌃ ⌥ ⇧)
                                 in key hints: true forces glyphs on, false
                                 forces them off, and unset keeps the
                                 platform default (glyphs on macOS, spelled
                                 out elsewhere)
  scrollbar string              control chat scrollbar visibility: default,
                                always, or never
  exit-banner default|compact|none
                                control the post-session banner: default shows
                                the Crush logo, compact shows only the resume
                                hint, none hides it entirely
  verbosity low|medium|max      control how much of each turn the chat shows:
                                max (default) shows everything, medium folds
                                thinking and read-only tools into a one-line
                                summary, low folds everything between the
                                prompt and the answer; summaries expand on
                                click or enter
  timestamps 12h|24h|off        choose the completion timestamp format (default
                                24h); off hides the timestamp
  completions-max-depth int     maximum directory depth shown by completions
  completions-max-items int     maximum items returned to completions
```

```bash
option ui compact true
option ui diff unified
option ui transparent true
option ui mouse false
option ui nerd-fonts false
option ui images false
option ui key-glyphs false
option ui scrollbar always
option ui exit-banner compact
option ui verbosity medium
option ui timestamps 12h
option ui completions-max-depth 4
option ui completions-max-items 200
```

Completion timestamps use the local timezone and include the date for replies
from an earlier day. The JSON equivalent is
`options.tui.timestamps`.

> [!IMPORTANT]
> These skill paths load by default — you do NOT need `skill-path`
> for them: `.agents/skills`, `.crush/skills`, `.claude/skills`,
> `.cursor/skills`.

> [!NOTE]
> The command palette's "Disable Background Color" and "Disable Mouse"
> toggles always write to the global config. If a project config
> also sets `transparent` or `mouse`, project settings win on the next
> launch (see [Where config lives](#where-config-lives)), so the toggle can
> look like it silently reverted.

## Composing configs

Because it's Bash, a shared base config is just a `source`:

```bash
# Unix-like: ~/.config/crush/crushrc
# Windows:   %USERPROFILE%\.config\crush\crushrc
source ~/team/crush-base.sh    # sets up providers, a few skills

# …but on this machine, drop a skill path the base added and add my own.
option reset skill-path
option skill-path ~/my/skills
```

`remove`, `rm`, and `option reset` all act on whatever was set earlier in the
script or pulled in via `source`. Later lines win, just like a shell.

## Legacy JSON

`crush.json` is the original format and is now deprecated. We plan to support
it for the forseeable future, but new configuration options will only be added
to Bash-based config.

```jsonc
{
  "$schema": "https://charm.land/crush.json",
  "providers": {
    "anthropic": { "api_key": "$ANTHROPIC_API_KEY" },
  },
  "models": {
    "large": { "provider": "anthropic", "model": "claude-sonnet-4-20250514" },
  },
  "permissions": { "allowed_tools": ["view", "ls", "grep"] },
}
```

For a full reference, See the [JSON schema](../../schema.json).

In JSON, only selected string fields (API keys, URLs, MCP/LSP commands and args,
headers) are shell-expanded at load time. In `crushrc` there's no such list —
it's all just Bash, and values are expanded once, by Bash. A single-quoted
`'$FOO'` stays the literal text `$FOO`.

Both formats are trusted code: they run with your shell privileges before the UI
appears. Don't launch Crush in a directory whose config you haven't read.

---

## Whatcha think?

We'd love to hear your thoughts on this project. Need help? We gotchu. You can
find us on:

- [Twitter](https://twitter.com/charmcli)
- [Slack](https://charm.land/slack)
- [Discord](https://charm.land/discord)
- [The Fediverse](https://mastodon.social/@charmcli)
- [Bluesky](https://bsky.app/profile/charm.land)

---

Part of [Charm](https://charm.land).

<a href="https://charm.land/"><img alt="The Charm logo" width="400" src="https://stuff.charm.sh/charm-banner-softy.jpg" /></a>

<!--prettier-ignore-->
Charm热爱开源 • Charm loves open source
