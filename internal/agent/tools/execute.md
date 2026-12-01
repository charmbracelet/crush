Run JavaScript in a sandbox to orchestrate tools and HTTP requests in one
program. The code is freeform JavaScript and runs asynchronously inside the
Crush process.

The sandbox exposes two globals:

- `tools` — an object of the agent's other tools. Call them by name, for
  example `const out = tools.read({ path: "internal/main.go" })`. Arguments
  are passed as a plain object. Tool errors throw JavaScript errors, so wrap
  risky calls in `try`/`catch` when you want to continue.
- `fetch(url, init?)` — performs an HTTP request and resolves to a response
  object with `{ ok, status, statusText, headers, text(), json() }`.

`console.log` output is captured and returned alongside the program result.
There are no imports, no filesystem access, and no timers. Programs are
limited to a small amount of output and a short timeout, so keep them focused.

Use an explicit `return` for multi-statement programs. A lone expression is
returned automatically. For example:

```js
const files = tools.glob({ pattern: "internal/**/*.go" });
return tools.grep({ pattern: "TODO", path: "internal" });
```
