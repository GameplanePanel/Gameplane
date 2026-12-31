# gameaction — Specification

**Status:** pre-v1 (v0.7.0)  
**Module / package:** `github.com/GameplanePanel/gameplane/gameaction`  
**Dependencies:** stdlib only (Go 1.27+)

## Purpose

The API and agent use this package to validate parameters, match command
implementations and render [named actions](../docs/module-authoring.md#actions).

- The API (`api/internal/ws/actions.go`) validates inputs on both transports.
  It renders stdin commands for pod attach and sends an implementation
  digest with scoped RCON requests.
- The agent (`agent/internal/actions/actions.go`) checks that digest against
  its loaded implementation, validates inputs again and renders the RCON
  command. Player moderation uses `CheckText` for Kick and Ban reasons.

The API separately checks the caller's grant and the command's classified
effects. An implementation match alone conveys no authority.

## Responsibilities

1. Validate raw user-supplied action parameters against declared specifications before any rendering occurs.
2. Reject console-injection vectors (control characters and the shell/RCON metacharacters ; & | $ ` \ " ') that would chain a second command on the same console line.
3. Enforce parameter types (string, int, bool, enum) and constraints.
4. Enforce a 512-character length cap on string parameters.
5. Enforce required-parameter checking and default value substitution.
6. Parse and compile command templates with strict missing-key errors.
7. Render compiled templates with validated parameters, exposing them as `.Params` in the template scope.
8. Compute the command and parameter digest for the API-to-agent implementation check.

## Non-goals / boundaries

- Does not execute commands — only validates and renders them. Execution is the caller's responsibility (API pod-attach or agent RCON).
- Does not authenticate or authorize users — RBAC is enforced upstream.
- Does not interact with Kubernetes objects directly — callers provide the parameter declarations and values.
- Does not persist state — validation and rendering are pure functions.

## Directory & package layout

```
gameaction/
├── action.go           # Core API: Param, Resolve, ResolveScoped, Command, Compile, Render, CheckText, ErrControlChar, ErrMetaChar
├── action_test.go      # Unit tests (91% coverage gate)
├── definition.go       # Implementation digest for scoped RCON dispatch
├── definition_test.go  # Digest compatibility and change detection
├── fuzz_test.go        # Fuzz target for Resolve
├── request.go          # Shared scoped action request decoder
├── request_test.go     # JSON ambiguity and input type regressions
├── strictjson/         # JSON key and null checks shared with the API
└── testdata/fuzz/FuzzResolve/corpus/  # Fuzz seed corpus
```

## External interface / contracts

### Types

**`Param`** — A declared action input parameter. Mirrors the CRD's `ActionParamSpec` (in `operator/api/v1alpha1/gametemplate_types.go`) and the agent's `ActionParam`.

```go
type Param struct {
  Name        string   // Parameter identifier
  DisplayName string   // User-facing label (for UI)
  Description string   // Help text
  Type        string   // "string" | "int" | "bool" | "enum"; "" defaults to "string"
  Default     string   // Fallback if not supplied
  Enum        []string // Valid values when Type == "enum"
  Required    bool     // Reject empty values if true
}
```

**`Command`** — A compiled command template. Opaque; created by `Compile`, rendered by `Render`.

```go
type Command struct {
  tmpl *template.Template
}
```

### Functions

**`DecodeScopedRequest(raw []byte) (Request, bool)`**

The API and agent limit each request to 16 KiB before decoding. The scoped
decoder accepts one JSON object with a string `id`, an optional string
`definition` and optional `params` containing string values. It rejects
duplicate keys, including case aliases, and explicit nulls. Omit a parameter
to use its declared default. An optional parameter also uses the default
for an empty string. A required parameter rejects an explicit empty string.

The API selects the authorization path and supplies the effective RCON
definition itself. A client value for `definition` or `consoleShortcut`
cannot grant access. The agent verifies the definition before rendering.

**`Definition(commands []string, params []Param) string`**

Returns the lowercase hexadecimal SHA-256 digest of the ordered commands
and parameter declarations encoded as JSON. Parameter display names and
descriptions are omitted from the comparison. Empty and absent parameter
and enum lists compare equally. Changes to accepted inputs, defaults or
command text change the digest. The API supplies this value to the agent
on [scoped RCON requests](../api/specs.md#named-game-actions-spec-039).
The approved permission definition also accounts for the trusted template,
transport and other backing inputs.

**`Resolve(decls []Param, got map[string]string) (map[string]string, error)`**

Validates raw user values against declared parameters. Returns a sanitized map or a validation error.

Behavior:
- Rejects a required param that was explicitly given an empty value, before any default is applied.
- Fills omitted parameters and empty optional values with their declared defaults.
- Rejects parameters whose required=true and (post-default) value is empty or whitespace-only.
- For non-empty values, calls `validateParam`, which:
  - **`int` type:** parses as base-10 int64 (post-trim), returns trimmed string; rejects non-integer strings.
  - **`bool` type:** accepts "true" or "false" (case-insensitive, post-trim); rejects other values.
  - **`enum`** requires an exact match without trimming and applies `CheckText` to the selected value.
  - **`string` type** (or empty Type): rejects control characters (ASCII 0x00–0x1f, 0x7f) and the metacharacters ; & | $ ` \ " ' (via CheckText), rejects strings over 512 chars, returns as-is.
- Returns the resolved map with all declared param names present (defaults may produce empty strings for optional params).

**`ResolveScoped(decls []Param, got map[string]string) (map[string]string, error)`**

Scoped requests use the same validation and defaults. They also reject unnamed or duplicate declarations and any input key absent from the declaration, including empty values. The API resolves a verified player target before this check. The agent repeats it on the resulting RCON arguments.

Input-character policy (via exported `CheckText`):
```go
// CheckText(s) error: ErrControlChar for r < 0x20 || r == 0x7f (wins when both present);
// ErrMetaChar for ; & | $ ` \ " '; nil otherwise. No length check.
```

**`Compile(name, command string) (*Command, error)`**

Parses a command template using Go's `text/template` package (strict mode: `missingkey=error`).

- `name` — template name, used in error messages only.
- `command` — the template string (e.g., `"say {{.Params.message}}"`).
- Returns a `*Command` or a parse error wrapping the template error.
- Template params are exposed to the template as `.Params` (a map).

**`(*Command).Render(params map[string]string) (string, error)`**

Executes the compiled template with the resolved parameters.

- Returns the rendered command string, trimmed of leading/trailing whitespace.
- Returns an error if the template references a missing key (enforced by `missingkey=error`) or if execution fails.
- Dispatch still requires the API's reviewed mapping and live authorization checks.

**CheckText(s string) (error)** — the shared free-text input policy. Also called by the agent's player-moderation reason validation (agent/internal/players sanitizeReason) so both paths share one character set.

## Key invariants

1. **Independent validation.** The API and agent each call `ResolveScoped` before rendering scoped commands. Legacy requests still use `Resolve`.

2. **Control-character rejection:** Every string parameter is scanned for ASCII control characters (0x00–0x1f, 0x7f) before rendering. This blocks console-injection attacks where a parameter value could contain a newline or carriage return to chain a second command.

3. **512-char limit:** String parameters are capped at 512 characters. Limit is enforced *before* template rendering, rejecting the parameter value itself, not the rendered output.

4. **Type enforcement:** Enums reject values outside the declared set. Ints reject non-numeric strings. Bools reject values outside {true, false}. Types are case-insensitive for bool (before lowercasing) and trimmed for int, but exact-match for enum.

5. **Required params:** A param with `Required: true` rejects a value that is explicitly given as empty or whitespace-only, even when a default is declared — a default only fills in a *missing* value, it never overrides one the caller supplied as empty. If no default is provided, a missing value is also rejected. If a default is provided, a missing value is filled with the default, then checked for emptiness.

6. **Template strictness:** `Compile` uses `missingkey=error`, so any template reference to a param that wasn't provided to `Resolve` (or declared) will fail at render time.

7. **Rendering is deterministic:** Template execution is pure — no function map is registered, so the template has no access to non-deterministic functions (randomness, time, I/O). Given the same template and params, rendering always produces the same output.

## Dependencies

**Stdlib only:**
- `fmt` — error formatting
- `strconv` — integer parsing
- `strings` — trimming, splitting, contains checks
- `text/template` — command template compilation and rendering
- `bytes`, `encoding/json`, `unicode` and `unicode/utf8` — request decoding, key comparisons and the 512-character cap
- `errors` — CheckText sentinel errors
- `crypto/sha256`, `encoding/hex` and `slices` — command implementation digest

No external modules.

## Security considerations

1. **Console injection:** The control-character guard is the primary defense against chaining commands on the same console line. Rejecting 0x00–0x1f and 0x7f stops CR, LF, NUL, ESC, DEL, and related codes that could terminate a command or start a new one. The same policy also rejects ; & | $ ` \ " ', which can break out of a quoted template argument.

2. **Template injection:** Compiling with `missingkey=error` prevents silent fallthrough to empty strings if a template references a param that `Resolve` didn't provide. This makes template errors visible and loud.

3. **Type confusion:** Requiring explicit type declarations (int, bool, enum) prevents a user-supplied string from being misinterpreted as a different type by the command renderer or console.

4. **Length limits:** The 512-char cap prevents resource exhaustion (very long strings passed to RCON or console stdin).

5. **Trust boundary:** Each caller (API and agent) validates independently. This is not just a convenience — it's a security boundary, because the API and agent run in different processes/containers and may have different threat models.

## Testing & coverage

The unit tests are in `action_test.go`, `definition_test.go`,
`request_test.go` and `strictjson/fields_test.go`.

**Test coverage:** 91% (enforced by `.testcoverage.yml`; total threshold 91%).

**Test cases cover:**
- Duplicate object keys, nulls, omitted arguments and non-string inputs (`TestUniqueFields`, `TestDecodeScopedRequest`, `TestDecodeScopedRequestRejectsAmbiguity`)
- Changes to commands and accepted parameters (`TestDefinitionBindsReviewedCommandsAndParameterContract`)
- Display-only changes and normalization of empty lists (`TestDefinitionIgnoresPresentationAndNormalizesEmptyParameters`)
- Default value substitution (`TestResolve_Defaults`)
- Required param enforcement (`TestResolve_RequiredMissing`)
- Control character rejection for all injection vectors: `\n`, `\r`, `\x00`, `\x1b`, `\x7f` (`TestResolve_RejectsControlChars`)
- Type validation: int, bool, enum, string (`TestResolve_IntBoolEnum`)
- String length limit at 512 chars (`TestResolve_TooLong`)
- Template parse errors (`TestCompile_BadTemplate`)
- Parameter substitution in templates (`TestRender_Params`)
- Missing-key errors in templates (`TestRender_MissingKey`)
- Shared text policy: allowed text, control chars, each metacharacter, control-over-meta precedence (`TestCheckText`)

## References

- **CRD types:** `operator/api/v1alpha1/gametemplate_types.go` — `ActionParamSpec`, `ServerActionSpec`
- **API usage:** `api/internal/ws/actions.go` — HTTP action dispatch over RCON or stdin
- **Agent usage:** `agent/internal/actions/actions.go` — RCON action execution
- **Module authoring:** `docs/module-authoring.md` — defines the `actions` field in `template.yaml`
- **CLAUDE.md:** repository map entry for `gameaction/` ("console-injection guard + command renderer (api, agent)")
