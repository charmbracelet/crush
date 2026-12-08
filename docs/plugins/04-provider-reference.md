---
title: Provider Plugin Reference
summary: Every provider flag a plugin can use, from OAuth sign-in to pricing.
description: Reference the provider add flags plugins use for OAuth flows, usage meters, jq gateways, model catalogs, and pricing, with worked examples.
tags: Provider Plugin Reference, OAuth, usage, gateway, catalog
---

These flags extend `provider add` — a plugin is a Bash script that runs at
config load through the same embedded interpreter as your `crushrc`, so the
same builtin adds a provider without a Crush release. The flags themselves
are listed under [`provider add`](/providers/reference#provider); this page
explains what each family does.

## OAuth providers

A provider authenticates with `--api-key` unless the `--oauth-*` flags
declare a flow. Any `--oauth-*` flag marks the provider as one that signs
in, which is what makes `crush login <id>` work for a provider Crush does
not ship:

<code-group>

```bash title="crushrc"
provider add example \
  --type openai-compat \
  --base-url "https://api.example.com/v1" \
  --oauth-issuer "https://auth.example.com" \
  --oauth-client-id crush \
  --oauth-scope openid \
  --oauth-scope offline_access
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "type": "openai-compat",
      "base_url": "https://api.example.com/v1",
      "auth": {
        "issuer": "https://auth.example.com",
        "client_id": "crush",
        "scopes": [
          "openid",
          "offline_access"
        ]
      }
    }
  }
}
```

</code-group>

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

<code-group>

```bash title="crushrc"
provider add example \
  --type completions \
  --base-url "https://api.example.com/v1" \
  --oauth-token-header X-Tenant "example-tenant" \
  --oauth-token-encoding json
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "type": "completions",
      "base_url": "https://api.example.com/v1",
      "auth": {
        "token_headers": { "X-Tenant": "example-tenant" },
        "token_encoding": "json"
      }
    }
  }
}
```

</code-group>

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

## Remaining quota

A plan that reports how much allowance is left can be read without any Crush
code: declare where the report lives, and `crush usage` prints it.

<code-group>

```bash title="crushrc"
provider add example \
  --usage-url "https://api.example.com/v1/remaining-quota" \
  --usage-method POST \
  --usage-groups groups
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "usage": {
        "url": "https://api.example.com/v1/remaining-quota",
        "method": "POST",
        "groups": "groups"
      }
    }
  }
}
```

</code-group>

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

<code-group>

```bash title="crushrc"
provider add example \
  --usage-url "https://api.example.com/quota" \
  --usage-groups groups \
  --usage-model-group fast "Fast models" \
  --usage-model-group pro "Pro models"
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "usage": {
        "url": "https://api.example.com/quota",
        "groups": "groups",
        "model_groups": {
          "fast": "Fast models",
          "pro": "Pro models"
        }
      }
    }
  }
}
```

</code-group>

A provider with one plan-wide allowance needs no mapping at all: every meter
applies. With a mapping declared, a model id it does not cover shows nothing,
because one family's limits beside another's model reads as a plan being spent
when it is not.

## Gateway adapters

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

## Model catalog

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

<code-group>

```bash title="crushrc"
provider add example --catalog-url "/v1/models" --catalog-program '…'
model add example/big-model --reasoning-effort medium
```

```json title="crush.json"
{
  "providers": {
    "example": {
      "catalog": {
        "url": "/v1/models",
        "program": "\u2026"
      },
      "models": [
        {
          "id": "big-model",
          "reasoning": {
            "default_effort_level": "medium"
          }
        }
      ]
    }
  }
}
```

</code-group>

Booleans are the exception: a declaration can add a capability, not veto one,
because `false` and "not stated" are the same value in config. Delete a model
from the listing by not selecting it in the program.

The catalog is fetched at load, under the same three-second budget as model
discovery, and its program is compiled then too — a jq typo fails startup
naming the provider rather than leaving it without models. If the fetch fails,
the provider keeps whatever models it declared.

## Pricing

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

A provider that declares an OAuth flow is a sign-in candidate until
`crush login <id>` stores its token: it appears in the model picker but is
not treated as a configured provider, so Crush asks you to authenticate
rather than selecting it with no credential.
