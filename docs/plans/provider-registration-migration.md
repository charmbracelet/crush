# Provider Registration and Auth Migration Plan

> Status: proposal. Nothing here is implemented yet.
>
> Goal: move Crush's provider registration away from crushrc-only
> definitions and hardcoded auth switches, toward an OpenCode-style model
> built from provider packages, integrations, and a credential store
> separate from config.

## 1. Executive summary

Crush currently mixes three concerns in one place:

1. **Provider definition**: how to reach a provider (`base_url`, `type`,
   models, headers). Defined in the catwalk catalog plus `provider add` in
   `crushrc`, with legacy `crush.json` still accepted.
2. **Credentials**: API keys and OAuth tokens. Written into the JSON data
   config (`providers.<id>.api_key`, `providers.<id>.oauth`).
3. **Auth UX**: hardcoded provider lists and per-provider switches in
   `internal/cmd/login.go`, `internal/cmd/logout.go`,
   `internal/login/login.go`, and `internal/ui/model/ui.go`.

OpenCode separates these:

- Providers are config records keyed by ID with a `package` field and
  per-model overlays.
- Provider behavior comes from a **plugin registry** (`ProviderPlugins`),
  not from a central switch.
- Auth lives in an **Integration** service with typed methods (OAuth,
  key, env, external, command) and a **Credential** service that stores
  many credentials per integration with one active.
- CLI (`auth list|login|logout|switch|export|import`) and TUI/app
  dialogs are thin clients over those services.

This plan introduces the same separation in Crush in five phases:

- Phase 0: compatibility scaffolding.
- Phase 1: credential store, decoupled from config.
- Phase 2: integration registry and OAuth method registry.
- Phase 3: `auth` CLI family.
- Phase 4: TUI accounts/connect/logout dialogs.
- Phase 5: provider package registry and config `package` field, making
  crushrc one input among several rather than the registration mechanism.

Every phase is independently shippable and keeps `crushrc`, `login`,
`logout`, and existing config files working.

## 2. Current Crush behavior (analysis)

### 2.1 Provider registration

- `crushrc` is the primary config format. The `provider` builtin in
  `internal/shellconfig/provider.go` writes into a `ConfigBuilder` map:
  `provider add <id> [--name] [--type] [--api-key] [--base-url] ...`.
- `internal/shellconfig/builder.go` marshals the accumulated map to JSON,
  which `internal/config/load.go` merges with JSON config files.
- Built-in provider metadata and models come from catwalk
  (`internal/config/provider.go`), and `configureProviders`
  (`internal/config/load.go:439`) overlays user config onto catalog
  entries.
- Provider behavior (protocol selection) is driven by `ProviderConfig.Type`
  (`catwalk.Type`: responses, completions, messages, ...) plus
  provider-specific branches in `configureProviders` and in the agent.
- There is no provider package/plugin registry. Adding a provider means
  touching catwalk data, `ProviderConfig`, and often provider-specific
  switches.

### 2.2 Credentials

- `ProviderConfig` holds `APIKey` and `OAuthToken` inline
  (`internal/config/config.go:103`).
- `ConfigStore.SetProviderAPIKey` (`internal/config/store.go:648`) writes
  `providers.<id>.api_key` and/or `providers.<id>.oauth` with `sjson`.
- `ConfigStore.RemoveConfigField` (`internal/config/store.go:572`) deletes
  credential fields on logout.
- Writes always target the JSON data config (`globalDataPath` =
  `~/.local/share/crush/crush.json`, workspace = `.crush/crush.json`),
  never `crushrc`. The Bash config is not round-trippable.
- OpenAI and xAI have special either-or rules: an API key removes the
  OAuth token and vice versa.
- OAuth refresh is a cross-process, single-flighted operation in
  `RefreshOAuthToken` (`internal/config/store.go:925`), guarded by a
  per-provider lock file.

### 2.3 Login/logout UX

**CLI login** (`internal/cmd/login.go`, `internal/login/login.go`):

- `crush login [platform]` with platforms hardcoded to
  `hyper`, `copilot`, `openai`, `grok`.
- `flowFor` switches on platform to a concrete flow
  (`hyperFlow`, `copilotFlow`, `openaiFlow`, `grokFlow`).
- Interactive terminal uses a dedicated mini Bubble Tea program
  (`internal/login/tui.go`); non-interactive falls back to plain output.
- Result is saved with `ws.SetProviderAPIKey(ScopeGlobal, id, token)`.

**CLI logout** (`internal/cmd/logout.go`, `internal/logout/`):

- Hardcoded `providerDisplayNames` map and a switch over the same four
  platforms.
- Prompts use a separate confirm/choose Bubble Tea package
  (`internal/logout/confirm.go`, `choose.go`).
- Removes `providers.<id>.api_key`, `.oauth`, and provider-specific
  model fields with `RemoveConfigField`.

**TUI auth** (`internal/ui/model/ui.go`, `internal/ui/dialog/`):

- Selecting a model triggers `handleSelectModel`, which checks
  `cfg.Providers.Get(providerID)` and opens an auth dialog.
- `openAuthenticationDialog` switches on provider ID to choose
  `NewOAuthHyper`, `NewOAuthCopilot`, `NewOAuthOpenAI`, `NewOAuthGrok`,
  `NewAuthMethod`, or `NewAPIKeyInput`.
- `AuthMethod` lets the user pick OAuth vs API key.
- `APIKeyInput` saves via `SetProviderAPIKey`.
- OAuth dialog saves the token via `SetProviderAPIKey` and reopens the
  model list.
- There is **no TUI logout/remove-account flow**. Logout is CLI-only.
- There is no concept of multiple accounts per provider, renaming,
  switching, or listing connections.

### 2.4 Server/client

- The TUI can run in client mode. Auth writes go over RPC:
  `SetProviderAPIKey`, `RemoveConfigField`, `RefreshOAuthToken`
  (`internal/server/config.go`, `internal/client/config.go`).
- There is no integration/credential RPC surface.

## 3. OpenCode model (analysis)

### 3.1 Provider config schema

`packages/schema/src/config/provider.ts` defines a `providers` record
keyed by provider ID:

```ts
// Simplified
{
  providers: {
    [providerID]: {
      canonical?: ProviderID,
      name?: string,
      env?: string[],
      package?: string,
      compatibility?: ...,
      settings?: { baseURL?, timeout?, ... },
      headers?: Record<string, string>,
      body?: Record<string, unknown>,
      models?: {
        [modelID]: {
          modelID?, type?, family?, name?, package?,
          settings?, headers?, body?,
          capabilities?, variants?, cost?, limit?, disabled?
        }
      }
    }
  }
}
```

Key ideas:

- The provider record is declarative and keyed by ID.
- `package` selects the provider implementation package.
- `settings` is a typed bag for endpoint/transport options.
- Models are a record with per-model overlays, not a flat array.
- No credentials in provider config. `env` only names environment
  variables.

### 3.2 Provider plugin registry

`packages/core/src/plugin/provider.ts` exports `ProviderPlugins`, an
ordered list of internal plugins (`AmazonBedrockPlugin`, `OpenAIPlugin`,
`GithubCopilotPlugin`, `XAIPlugin`, ...). Each plugin contributes
providers, models, and auth methods by transforming the provider list.

`packages/core/src/config/plugin/provider.ts` overlays user-configured
providers on top of plugin/catalog providers:

- Configured providers automatically get a `key` method
  (`"Manually enter API Key"`).
- A configured `env` list adds an `env` method.
- Model overlays, variants, cost, limits, and compatibility are applied
  in a late transform.

### 3.3 Integrations and credentials

- `Integration.Info` (`packages/schema/src/integration.ts`) has an ID,
  name, metadata, methods, and connections.
- Methods are a tagged union: `oauth`, `command`, `key`, `external`,
  `env`.
- `Credential.Info` (`packages/core/src/credential.ts`) stores multiple
  credentials per integration, each with an ID, label, and value union
  (`OAuth`, `Key`, `External`).
- Credentials live in SQLite (`CredentialTable`), not config.
- Exactly one credential per integration is active; `activate` switches.
- OAuth implementations provide `authorize` (`auto` or `code`),
  `refresh`, `revoke`, and `label`
  (`packages/core/src/integration.ts`).
- `remove` deletes a credential; `revoke` signs out remotely first when
  supported.

### 3.4 CLI UX

`packages/cli/src/commands/commands.ts` defines:

```
crush auth list   [--format default|json]
crush auth login  [integration] [--method] [--answer ...]
crush auth logout [integration] [credential]
crush auth switch [integration] [credential]
crush auth export [integration]
crush auth import [file]
crush login ...   (hidden alias for auth login)
```

Behavior:

- `login` resolves an integration (optionally discovering a well-known
  URL), picks a connect method, answers the method form, then runs
  `key`, `oauth`, `command`, or `external`.
- `logout` picks an integration and a credential, then removes it.
- `switch` picks a credential and activates it.
- `list` shows connected integrations and connections, with env-backed
  connections labeled distinctly.
- Non-interactive mode requires explicit target/credential/method
  arguments.

### 3.5 TUI/app UX

- TUI `DialogIntegration` lists integrations. If already connected it
  opens `manageConnections`:
  - "Add account"
  - connected accounts with an active marker
  - select to activate, rename, delete (two-step confirm)
  - OAuth flows support auto callback or pasted code
- App Settings > Providers shows connected/available providers,
  connect dialog, account menu (activate/remove), and disconnect with a
  confirmation dialog.
- `useConnected`/`hasConnectedProvider` decide whether onboarding is
  needed based on integration connections, providers, and models.

## 4. Gap analysis

| Concern | Crush today | OpenCode | Target for Crush |
|---|---|---|---|
| Provider definition | catwalk + crushrc `provider add` + JSON | config record with `package` + plugins | config record with `package` + Go provider package registry; crushrc is an adapter |
| Provider behavior | `ProviderConfig.Type` + provider-specific switches | provider plugins | `Package` selects a driver; remove central switches |
| Credentials | inline in config JSON | separate SQLite credential service | separate SQLite credential store |
| Accounts | one credential per provider | many credentials per integration, one active | many credentials per integration, one active |
| Auth capabilities | hardcoded 4 OAuth providers | integration methods registry | integration + method registry |
| CLI | `login`/`logout` hardcoded | `auth` family | `auth` family, `login`/`logout` aliases |
| TUI auth | connect only | connect, accounts, switch, remove | connect, accounts, switch, remove |
| Logout UI | none | account remove + disconnect | account remove + disconnect |
| Env credentials | API key template | `env` method | `env` method + resolved at runtime |

## 5. Target architecture

### 5.1 New packages

```
internal/
  credential/
    credential.go        // types, Value union, Store interface
    store.go             // SQLite-backed store in the existing Crush DB
    schema.go            // credential table schema, versioning, migrations
    refresh.go           // single-flight, rotation-safe refresh
    migrate.go           // legacy config credential import
  integration/
    integration.go       // Info, Method union, Connection
    registry.go          // RegisterIntegration, RegisterOAuthMethod
    oauth.go             // OAuthImplementation interface + attempt state
    env.go               // env-derived methods
  provider/
    registry.go          // RegisterPackage, lookup by ID/package
    package.go           // ProviderPackage interface
    drivers/             // one file per package (openai, anthropic, ...)
```

These packages must not import `internal/config` or `internal/ui` to
avoid cycles. `config` imports `credential`, `integration`, and
`provider`.

### 5.2 Provider config schema

Add `Package`, `Env`, and `Canonical` fields to `ProviderConfig` and keep
the existing fields as overlays:

```go
type ProviderConfig struct {
    ID        string `json:"id,omitempty"`
    Name      string `json:"name,omitempty"`
    Canonical string `json:"canonical,omitempty"` // NEW: canonical provider ID
    Package   string `json:"package,omitempty"` // NEW: closed provider driver
    Type      catwalk.Type `json:"type,omitempty"` // legacy endpoint type
    BaseURL   string `json:"base_url,omitempty"`
    Env       []string `json:"env,omitempty"` // NEW: env var names
    // No APIKey/OAuthToken in the long-term shape.
    // Keep them during migration with `json:"-"`-style migration handling.
    Settings map[string]any `json:"settings,omitempty"`
    Headers  map[string]string `json:"headers,omitempty"`
    Body     map[string]any `json:"body,omitempty"`
    Models   map[string]ModelConfig `json:"models,omitempty"` // NEW record shape
    // Legacy fields remain accepted.
    APIKey     string `json:"api_key,omitempty"`
    OAuthToken *oauth.Token `json:"oauth,omitempty"`
}
```

For compatibility, keep the existing `Models []catwalk.Model` during a
transition and accept both array and record forms. Internally normalize
to the record shape. The record form is required to support per-model
overlays and variants the way OpenCode does.

Recommended JSON shape after migration:

```json
{
  "providers": {
    "anthropic": {
      "package": "anthropic",
      "name": "Anthropic",
      "env": ["ANTHROPIC_API_KEY"],
      "settings": {"baseURL": "https://api.anthropic.com"},
      "models": {
        "claude-sonnet-4-5": {
          "modelID": "claude-sonnet-4-5",
          "name": "Claude Sonnet 4.5",
          "limit": {"context": 200000, "output": 64000},
          "cost": {"input": 3, "output": 15}
        }
      }
    }
  }
}
```

### 5.3 Provider package registry

```go
// internal/provider/package.go
type Package interface {
    ID() string
    // Capabilities describes auth methods and endpoint defaults.
    Capabilities() Capabilities
    // Configure turns a provider config into a runtime provider.
    Configure(ctx context.Context, in ConfigureInput) (Provider, error)
}
```

Built-in packages are registered at init time:

```go
func init() {
    Register("anthropic", newAnthropicPackage)
    Register("openai-responses", newOpenAIResponsesPackage)
    Register("openai-completions", newOpenAICompletionsPackage)
    Register("google", newGooglePackage)
    Register("google-vertex", newVertexPackage)
    Register("amazon-bedrock", newBedrockPackage)
    Register("github-copilot", newCopilotPackage)
    // ...
}
```

Mapping from legacy `catwalk.Type` to package:

| catwalk.Type | Package |
|---|---|
| `responses` | `openai-responses` |
| `completions` | `openai-completions` |
| `messages` | `anthropic-messages` |
| `google` | `google` |
| `google-vertex` | `google-vertex` |
| `bedrock` | `amazon-bedrock` |
| custom/enriched (`ollama`, `litellm`) | same name |

The registry is **closed**: `package` must name a compiled-in driver.
There is no plugin loading or free-form package resolution. This matches
Crush's static Go build and gives deterministic errors instead of runtime
surprises. A future extension can add a plugin hook without changing the
config shape.

Canonical aliases are also closed. A provider may set `canonical` to map
its ID onto a canonical provider. The first aliases are:

| Alias | Canonical | Notes |
|---|---|---|
| `openai` | `openai` | canonical OpenAI ID |
| `openai-compatible` | `openai` | OpenAI wire protocol, custom endpoint |

The alias is applied before package resolution, so `openai-compatible`
reuses the `openai` driver while keeping its own `base_url`, headers, and
models.

Resolution order for a provider:

1. Apply `canonical` if present, then explicit `package` in config.
2. Provider ID if a package with that ID exists.
3. `type` mapped through the table above.
4. Error that names the valid packages and suggests `canonical` when the
   ID looks like a known alias.

The registry replaces the provider-specific switches in
`configureProviders` and the agent. Catwalk remains the catalog source for
IDs, names, models, and default endpoints.

### 5.4 Integration registry

```go
// internal/integration/integration.go
type Info struct {
    ID          string
    Name        string
    Methods     []Method
    Connections []Connection
    Metadata    map[string]any
}

type Method interface{ method() }

type OAuthMethod struct {
    ID    string
    Label string
    Form  []FormField
}
type KeyMethod struct{ Label string; Form []FormField }
type EnvMethod struct{ Names []string }
type ExternalMethod struct{ ID, Label string; Form []FormField }
type CommandMethod struct{ ID, Label string; Command []string }

type OAuthImplementation struct {
    IntegrationID string
    Method        OAuthMethod
    Authorize     func(ctx context.Context, answer FormAnswer) (*Authorization, error)
    Refresh       func(ctx context.Context, cred Credential) (Credential, error)
    Revoke        func(ctx context.Context, cred Credential) error
    Label         func(cred Credential) string
}
```

Registration:

```go
func init() {
    RegisterOAuth("hyper", OAuthImplementation{...})
    RegisterOAuth("github-copilot", OAuthImplementation{...})
    RegisterOAuth("openai", OAuthImplementation{...})
    RegisterOAuth("xai", OAuthImplementation{...})
}
```

The OAuth implementations wrap the existing
`internal/oauth/{hyper,copilot,openai,grok}` packages, so the protocol
code is reused. The difference is that `login.flowFor` and the UI switch
disappear; the registry supplies the flow.

Env methods are derived from `ProviderConfig.Env`. Key methods are added
for any package that supports API keys.

### 5.5 Credential store

Types:

```go
type Value interface{ isCredential() }

type OAuth struct {
    AccessToken  string
    RefreshToken string
    ExpiresAt    time.Time
    AccountID    string
    Extra        map[string]string
}
type Key struct{ Key string }
type External struct{ Provider string; Reference string }
type Env struct{ Names []string }

type Info struct {
    ID            string
    IntegrationID string
    Label         string
    Value         Value
    Active        bool
    CreatedAt     time.Time
    UpdatedAt     time.Time
}
```

Store interface:

```go
type Store interface {
    List(ctx context.Context) ([]Info, error)
    ListByIntegration(ctx context.Context, integrationID string) ([]Info, error)
    Get(ctx context.Context, id string) (Info, bool, error)
    Create(ctx context.Context, in CreateInput) (Info, error)
    Activate(ctx context.Context, id string) error
    Update(ctx context.Context, id string, in UpdateInput) error
    Remove(ctx context.Context, id string) error
    Refresh(ctx context.Context, id string, refresh func(OAuth) (OAuth, error)) (OAuth, error)
}
```

Storage:

- SQLite table `credentials` in the existing Crush database, alongside
  sessions and other machine-owned state. No new database file.
- Schema is owned by a versioned migration under
  `internal/db/migrations/`; `schema.go` holds the typed row mapping and
  the minimum supported schema version.
- Columns: `id`, `integration_id`, `label`, `value_type`, `value_json`,
  `active`, `created_at`, `updated_at`, plus a partial unique index that
  enforces at most one active credential per integration.
- Use the existing DB connection and transaction helpers. `Create`,
  `Activate`, and `Remove` run in a transaction so the active marker can
  never be left inconsistent.
- Do not add credential values to config or expose them through
  `Config`. Reads go through the store only.
- Migration notes: the table is additive, so older Crush versions ignore
  it. Downgrade leaves credentials in place but unread; document that
  legacy config fields remain the fallback until the support window
  closes. Release notes should tell users to back up the DB before the
  first migration.

Selection rules for a provider:

1. Active stored credential for the integration.
2. Environment variable named by the integration's `env` method.
3. Legacy `providers.<id>.api_key` (during migration).
4. Legacy `providers.<id>.oauth` (during migration).
5. No credential.

The active credential is resolved by the credential store, not by
`ProviderConfig`. `HasAPIKey` becomes a credential-store query.

Both string keys and env keys are first-class. A stored `Key` credential
is a string; an `Env` credential names variables and is resolved at
runtime. Env connections appear in listings as read-only rows alongside
stored keys and cannot be edited or removed through the store; the user
must change the environment instead.

### 5.6 Config resolution changes

`configureProviders` becomes:

1. Build the provider definition list from config (record + legacy array).
2. Apply `canonical` aliases, then resolve each definition's `package`
   through the closed provider registry.
3. Resolve credentials through the credential store (with legacy
   fallback).
4. Merge catwalk metadata and model overlays.
5. Build runtime providers through the package.

`SetProviderAPIKey` and `RemoveConfigField` are no longer used for auth.
They stay as deprecated wrappers that call the credential store, so
out-of-tree callers and older clients keep working for two minor
releases. Legacy inline credentials (`providers.*.api_key` and `.oauth`)
remain readable as a fallback for exactly two minor releases after
Phase 1 ships.

### 5.7 Server/client RPC

Add to the proto/server/client:

```
ListIntegrations
ConnectKey(integrationID, methodID, key, answer)
ConnectCommand(integrationID, methodID, answer)
OAuthConnect(integrationID, methodID, answer) -> attempt
OAuthCancel(integrationID, attemptID)
OAuthSubmit(integrationID, attemptID, code)
ListCredentials
ActivateCredential(credentialID)
RemoveCredential(credentialID)
RefreshCredential(credentialID)
```

`ConnectCommand` runs the method's local command, reads a token from
stdout, and stores it as a `Key` credential. It never persists the
command output in config. Env connections are returned as read-only
`Env` values and have no activate or remove RPC.

Events: `credential.updated`, `integration.updated`,
`provider.updated`. The TUI subscribes and refreshes.

Keep `SetProviderAPIKey` and `RemoveConfigField` RPCs for compatibility;
implement them in terms of credentials.

## 6. CLI design

Replace the two commands with one family while keeping aliases:

```
crush auth list   [--format default|json]
crush auth login  [integration] [--method ID] [--answer KEY=VALUE ...]
crush auth logout [integration] [credential]
crush auth switch [integration] [credential]
crush auth export [integration]
crush auth import [file]

crush login  ...  // alias for auth login
crush logout ...  // alias for auth logout
```

`auth login` flow:

1. Resolve integration by ID or name; if omitted, show a searchable
   picker sorted by popularity and connected state.
2. Resolve method (OAuth/key/env/external/command). If one method, use it.
3. Answer the method form (OAuth device/browser, API key, command, etc.).
4. For `command`, run the local command, capture the token from stdout,
   and store it as a key credential.
5. Store the credential, activate it, and refresh providers.
6. Print a short result.

`auth logout` flow:

1. Resolve integration and credential. If omitted, pick from connected
   accounts.
2. If the connection is env-only, explain that the variable must be
   unset instead.
3. Revoke remotely when supported, then remove the credential.
4. If it was the last credential, report disconnection.

`auth switch` activates a stored credential. `auth list` shows:

```
Integration      Account              Type
Anthropic        work                 stored
GitHub Copilot   user@example.com     stored
OpenAI           $OPENAI_API_KEY      environment
```

Env rows are read-only and shown alongside stored keys. They are
discovered from `env` methods and cannot be switched or logged out;
`auth logout` on one explains which variable to unset.

Non-interactive mode requires explicit arguments, matching OpenCode.

## 7. TUI design

### 7.1 New Accounts dialog

Add `internal/ui/dialog/accounts.go` (or extend the existing dialog
package):

- Opened from the model picker (e.g. `a` for accounts), the command
  palette (`/accounts`), and the auth flow.
- Lists integrations with connections. Each row shows integration name
  and connection summary.
- Env-backed connections are listed as read-only environment rows. They
  show the variable name and cannot be renamed, activated, or removed.
- Selecting a connected integration opens account management:
  - Add account
  - Connected accounts with active marker
  - `enter` activates
  - `r` renames
  - `d` removes (two-step confirm)
  - `esc` back
- Selecting an unconnected integration starts the method picker.

### 7.2 Unified method picker

`AuthMethod` becomes data-driven from `Integration.Methods`:

- OAuth, key, and command methods appear as cards only when registered.
- A `command` card explains that it runs a local command and stores the
  token it prints.
- Env-only integrations show an explanatory screen instead of a fake
  form.
- No provider-ID switch in `openAuthenticationDialog`; it asks the
  integration registry for methods.

### 7.3 OAuth dialog

Reuse the existing `OAuth` dialog, but inject an
`integration.OAuthImplementation` instead of a per-provider
`OAuthProvider`. The dialog already supports:

- browser and device flows
- pasted code
- success/error states
- save via credential store

After success, refresh credentials and reopen the model list.

### 7.4 Logout in the TUI

The account management dialog covers logout:

- Removing the last credential for an integration is a disconnect; show
  a confirmation.
- Removing one of several credentials only removes that account.
- Env-backed connections cannot be removed from the UI; explain that the
  variable must be unset.
- Revoke remotely when the OAuth implementation supports it.

This gives Crush the missing TUI logout path without adding a second
parallel dialog family.

## 8. Moving provider registration off crushrc

This is the core of the request. The move is deliberately incremental so
users are never forced to rewrite configs.

### 8.1 Principle

`crushrc` remains a supported **input** and a great scripting surface.
It stops being the **only** place providers can be registered and stops
being the source of truth for credentials.

The source of truth becomes:

- Provider definitions: config record (`providers` keyed by ID) with
  `package`.
- Credentials: credential store.
- Capabilities: integration/provider registries.

`crushrc`'s `provider` builtin becomes a thin adapter that writes the
same record shape into the config builder. This mirrors OpenCode, where
config files and plugins both feed one provider list.

### 8.2 Add `package` and `env` to the builtin

Extend `internal/shellconfig/provider.go`:

```bash
provider add anthropic \
  --package anthropic \
  --name Anthropic \
  --env ANTHROPIC_API_KEY \
  --base-url https://api.anthropic.com
```

- `--package` is optional; it defaults from `--type` or the provider ID.
- `--env` is repeatable and emits `env: [NAME]`.
- `--api-key` remains supported during migration but should be
  discouraged in docs in favor of `--env` or `crush auth login`.
- `--settings`, `--header`, `--body` map to the new `settings`,
  `headers`, `body` fields.

### 8.3 Stop writing credentials to config

- `SetProviderAPIKey` writes to the credential store.
- `RemoveConfigField` for `providers.*.api_key` / `.oauth` is handled by
  the migration shim and the credential store.
- Legacy credentials found in config are imported on first use, then the
  fields are removed from the machine-owned data config. User-authored
  `crushrc` and `crush.json` are never rewritten.
- Keep reading legacy fields for exactly two minor releases after Phase 1
  ships, then remove the fallback.

### 8.4 Normalize provider records

- Accept both `models` as an array (legacy) and as a record (new).
- Normalize internally to the record shape so per-model overlays work.
- Accept `settings.baseURL` as an alias for `base_url`.
- Add `headers`/`body` aliases for `extra_headers`/`extra_body`.
- Preserve unknown fields on load to avoid breaking forward-compatible
  configs.

### 8.5 Provider package resolution

- Built-in packages are registered in `internal/provider/drivers`.
- The package set is closed; there is no dynamic loading.
- Catwalk catalog entries gain an optional `Package` hint, defaulting to
  the type mapping.
- `canonical` aliases (`openai`, `openai-compatible`) resolve before
  package lookup.
- Custom providers must specify `package` or a known `type`. If neither
  resolves, fail with a message that names the supported packages.
- Remove provider-ID switches from `configureProviders`, the agent, and
  the UI. Provider behavior comes from the package.

### 8.6 Registration flow after migration

```
crushrc / crush.json / registered provider packages
        │
        ▼
Config provider records (keyed by ID, with package)
        │
        ├── catwalk catalog (names, models, defaults)
        ├── provider registry (package behavior)
        └── credential store (active credential per integration)
        │
        ▼
Runtime providers + models
```

`crushrc` is one arrow into the same pipeline, not a special case.

### 8.7 Deprecation policy

- Do not remove `crushrc` provider registration.
- Do not auto-rewrite user files.
- Keep legacy inline credentials readable for exactly two minor releases
  after Phase 1 ships, then remove the fallback.
- Warn only when a legacy credential field is loaded, and only once per
  process.
- Provide `crush auth import` for scripts and `crush config convert`
  later if JSON config is retired.

## 9. Phased implementation

### Phase 0: scaffolding and compatibility

- Add `internal/credential`, `internal/integration`, and
  `internal/provider` package skeletons with types and registries.
- Add the `credentials` table migration and a SQLite store skeleton.
- Add `Package`, `Env`, and `Canonical` fields to `ProviderConfig`
  (unused).
- Add config normalization for record-shaped models and
  `settings.baseURL`.
- Keep all behavior unchanged.
- Tests: closed registry lookup, alias resolution, config normalization,
  store round-trip, migration idempotency.

### Phase 1: credential store

- Implement the SQLite store with list/get/create/activate/update/remove
  and a transaction that keeps one active credential per integration.
- Implement rotation-safe `Refresh` by moving the logic from
  `ConfigStore.RefreshOAuthToken`.
- Add legacy import from `providers.*.api_key` and `.oauth`.
- Add credential resolution used by `configureProviders`.
- Make `SetProviderAPIKey` write credentials and stop writing OAuth to
  config. Keep API-key config writes behind a compatibility flag for two
  minor releases.
- Add server/client RPCs and keep old RPCs as wrappers.
- Tests: import, either-or OpenAI/xAI, refresh races, concurrent
  activate/remove, active uniqueness, removal, active selection.

### Phase 2: integration registry and OAuth methods

- Implement integration info, methods, connections.
- Wrap existing OAuth packages in registered implementations.
- Derive key/env methods from provider config.
- Implement the `command` method: run a configured local command,
  capture stdout as a token, and store it as a key credential.
- Replace `login.flowFor` with registry lookup.
- Add `auth` CLI family; keep `login`/`logout` as aliases.
- Tests: method resolution, OAuth auto/code, key/env/command login,
  command failure and timeout, logout, switch, list, non-interactive
  errors.

### Phase 3: TUI accounts and logout

- Add accounts dialog and account management.
- Make `AuthMethod` data-driven from integration methods.
- Inject OAuth implementations into the OAuth dialog.
- Add remove/rename/switch and disconnect confirmation.
- Add events and refresh after credential changes.
- Tests: dialog state transitions, active marker, last-credential
  confirmation, env-only explanation, OAuth success/failure.

### Phase 4: provider packages

- Add provider package interface and drivers.
- Register the closed package set and canonical aliases (`openai`,
  `openai-compatible`).
- Map catwalk types to packages.
- Route provider configuration through the registry.
- Remove provider-specific switches from `configureProviders` and the
  agent where safe.
- Add `--package` and `--env` to the crushrc builtin.
- Tests: package resolution, canonical aliases, legacy type fallback,
  custom providers, model overlays, headers/body/settings.

### Phase 5: cleanup and docs

- Deprecate inline credential fields in docs.
- Remove dead per-provider auth switches.
- Update `docs/config/README.md`, `docs/crushrc/README.md`,
  `docs/plans/config-backlog.md`, and the config schema.
- Add migration notes and examples for `crushrc`, JSON, and CLI auth.
- Tests: golden configs, schema validation, end-to-end login/logout.

## 10. Acceptance criteria

- A user can add a provider in JSON or crushrc with a `package`, without
  touching Go code.
- A user can connect with OAuth, an API key, or a local command from the
  CLI and the TUI; env connections are detected and shown read-only.
- A user can log out from the TUI and CLI, including removing one of
  several accounts.
- Credentials are never written into provider config in new flows.
- Legacy credentials in config are read and migrated without data loss.
- `crush login`, `crush logout`, and existing crushrc files keep working.
- OpenAI and xAI still enforce either-or credentials.
- OAuth refresh remains single-flighted and cross-process safe.
- Provider-specific switches are gone from auth; adding a provider is a
  registry entry plus catalog data.

## 11. Risks and mitigations

| Risk | Mitigation |
|---|---|
| SQLite migration failure or DB corruption | Additive migration, schema version gate, transactional apply, backup guidance in release notes; quarantine only on unrecoverable read |
| Refresh token reuse | Reuse existing per-provider lock and disk-token adoption logic |
| Concurrent credential writes | SQLite transactions plus the existing in-process mutex; partial unique index enforces one active credential |
| Breaking crushrc users | Keep builtin and legacy fields; never auto-rewrite |
| Provider behavior regressions | Keep catwalk metadata; add package parity tests before removing switches |
| Closed registry rejects a custom driver | Clear error names valid packages; `canonical` aliases cover compatible endpoints |
| Server/client skew | Add new RPCs; keep old RPCs as wrappers for two minor releases |
| Secret leakage in logs | Never log credential values; redact in errors |
| Migration confusion | Warn once, document, provide export/import |

## 12. Resolved decisions

1. **Credential storage: SQLite.** Credentials live in a `credentials`
   table in the existing Crush database, not a separate `auth.json`.
   This matches OpenCode, centralizes state, and reuses the DB migration
   and transaction machinery.
2. **Provider packages: closed registry.** `package` must name a
   compiled-in driver. There is no plugin loading in v1. Errors list the
   valid packages.
3. **Canonical aliases: yes.** `openai` and `openai-compatible` are the
   first canonical aliases, mapping onto the `openai` driver while
   preserving per-provider endpoint, headers, and models.
4. **Env and string keys: both.** Stored string keys and env-backed
   connections are both supported. Env connections are read-only rows
   resolved at runtime; stored keys can be created, switched, and
   removed.
5. **Legacy inline credentials: two minor releases.** Read and migrate
   `providers.*.api_key` and `.oauth` for exactly two minor releases
   after Phase 1 ships, then remove the fallback.
6. **`command` auth method: yes.** Support it in v1: run a local command,
   capture the token from stdout, and store it as a key credential. It is
   wired through the integration registry, CLI, RPC (`ConnectCommand`),
   and TUI method picker.
