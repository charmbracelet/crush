---
title: Web Search
summary: Choose the search engine Crush uses to look things up on the web, including paid APIs and your own.
description: Switch Crush's web search from the free DuckDuckGo default to Brave, Kagi, or any HTTP search API such as SearXNG, with API keys, billing safeguards, jq result mapping, and the websearch command reference.
tags: web search, websearch, Brave, Kagi, SearXNG, DuckDuckGo, jq
---

When an agent needs to look something up, it hands the question to a small
model that searches the web and reads the pages it finds. By default that
search goes to DuckDuckGo, which is free and needs no setup. You can point it
at another engine instead.

| Provider     | Cost              | API key                |
| ------------ | ----------------- | ---------------------- |
| `duckduckgo` | Free (default)    | None                   |
| `brave`      | Billed per search | `BRAVE_SEARCH_API_KEY` |
| `kagi`       | Billed per search | `KAGI_API_KEY`         |

Get a key from the [Brave Search API](https://api.search.brave.com) or the
[Kagi API portal](https://kagi.com/api), then select the provider:

<code-group>

```bash title="crushrc"
websearch use kagi
```

```json title="crush.json"
{
  "tools": {
    "web_search": { "provider": "kagi" }
  }
}
```

</code-group>

Crush reads the key from the environment variable in the table. To keep it
somewhere else, set it on the provider:

<code-group>

```bash title="crushrc"
websearch use kagi
websearch add kagi --api-key "$(op read op://private/kagi/api-key)"
```

```json title="crush.json"
{
  "tools": {
    "web_search": {
      "provider": "kagi",
      "providers": {
        "kagi": { "api_key": "$(op read op://private/kagi/api-key)" }
      }
    }
  }
}
```

</code-group>

## Paid providers

Brave and Kagi charge for every search, so Crush is careful with them:

- A paid provider is only used when you select it. Having its API key in your
  environment selects nothing.
- Without a key, Crush reports the missing key and sends no request.
- The model is told each search is billed, and the permission prompt for a web
  search names the provider and says it is billed.
- A query repeated during the same lookup is answered from memory instead of
  being searched (and billed) again.
- When the provider rejects the key, is out of credit, or is rate limiting,
  the model is told not to retry.
- Redirects are not followed, so your API key is only ever sent to the
  provider's own address.

Mark a custom provider as paid with `--paid true` (`"paid": true`) to get the
same treatment.

## Custom providers

Any search API that answers with JSON can be added. A provider is one HTTP
request and a [jq](https://jqlang.org) program that turns the response into
results. For example, a [SearXNG](https://docs.searxng.org) instance:

<code-group>

```bash title="crushrc"
websearch use searxng
websearch add searxng \
  --url 'https://searx.example.com/search?q={query}&format=json' \
  --results '[.results[] | {title, url, snippet: .content}]'
```

```json title="crush.json"
{
  "tools": {
    "web_search": {
      "provider": "searxng",
      "providers": {
        "searxng": {
          "url": "https://searx.example.com/search?q={query}&format=json",
          "results": "[.results[] | {title, url, snippet: .content}]"
        }
      }
    }
  }
}
```

</code-group>

How the request is built:

- `url` is where the search goes. `{query}` becomes the search terms, `{count}`
  the number of results the model asked for (up to 20), and `{api_key}` the
  provider's key, all URL-escaped.
- `headers` are sent with the request. `{api_key}` is filled in their values,
  so `Authorization: Bearer {api_key}` works.
- `body`, when set, is a jq program that builds a JSON body from
  `{"query": ..., "count": ...}` and turns the request into a POST. Kagi's is
  `{query: .query, limit: .count}`.
- `results` is a jq program that maps the JSON response to an array of
  `{title, url, snippet}`. Entries without a `url` are dropped.

`url`, `api_key`, and `headers` expand `$VAR` and `$(command)` like the rest of
the config. A provider that uses `{api_key}` refuses to search while the key is
empty.

An entry named `brave` or `kagi` overrides only the fields you set, keeping the
rest of the built-in definition. `duckduckgo` can't be redefined. An unknown
provider name, a provider without `url` or `results`, or a jq program that
doesn't compile stops Crush at startup with an error.

## `websearch`

Choose and define web search providers.

```text
Usage:
  websearch [command]

Available Commands:
  use       Select the provider web searches use
  add       Add or update a provider
  remove    Remove a provider
  rm        Alias for remove
```

#### `websearch use`

```text
Usage:
  websearch use <provider>
```

`<provider>` is `duckduckgo`, `brave`, `kagi`, or a name defined with
`websearch add`.

#### `websearch add`

Add a provider, or update one with the same name. For `brave` and `kagi`, only
the flags you pass change.

```text
Usage:
  websearch add <name> [flags]

Flags:
      --url string               request URL; {query}, {count}, and {api_key}
                                 are filled in
      --api-key string           API key, available as {api_key}
      --header key value         request header (repeatable); {api_key} is
                                 filled in
      --body jq                  jq program building a JSON request body from
                                 {query, count}; makes the request a POST
      --results jq               jq program mapping the response to
                                 [{title, url, snippet}]
      --paid bool                each search is billed
```

#### `websearch remove`

```text
Usage:
  websearch remove <name>
  websearch rm <name>
```
