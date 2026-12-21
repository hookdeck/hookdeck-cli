# AGENTS Guidelines for Hookdeck CLI

This repository contains the Hookdeck CLI, a Go-based command-line tool for managing webhook infrastructure. When working with this codebase, please follow these guidelines to maintain consistency and ensure proper functionality.

## 1. Project Structure & Navigation

### Core Directories
- `pkg/cmd/` - All CLI commands (Cobra-based)
- `pkg/hookdeck/` - API client and models
- `pkg/config/` - Configuration management
- `pkg/listen/` - Local webhook forwarding functionality
- `main.go` - Main entry point (repo root)
- `REFERENCE.md` - Complete CLI documentation and examples

### Key Files
- `https://api.hookdeck.com/2026-09-01/openapi` - API specification (source of truth for all API interactions)
- `pkg/cmd/sources/` - Fetches and caches the OpenAPI spec for source type enum and auth rules; use for validation and help in source and connection management
- `pkg/cmd/helptext.go` - Shared Short/Long help for resource commands (sources, connections); use when adding or editing command help to avoid duplication
- `.plans/` - Implementation plans and architectural decisions
- `AGENTS.md` - This file (guidelines for AI agents)

## 2. OpenAPI to CLI Conversion Standards

When adding new CLI commands that interact with the Hookdeck API, follow these conversion patterns:

### Parameter Mapping Rules
```bash
# Nested JSON objects → Flat CLI flags
API: { "configs": { "strategy": "final_attempt" } }
CLI: --strategy final_attempt

# Arrays → Comma-separated values
API: { "connections": ["conn_1", "conn_2"] }
CLI: --connections "conn_1,conn_2"

# Boolean presence → Presence flags
API: { "channels": { "email": {} } }
CLI: --email

# Complex objects with values → Value flags
API: { "channels": { "slack": { "channel_name": "#alerts" } } }
CLI: --slack-channel "#alerts"
```

### Flag Naming Conventions
- **Resource identifiers**: Always `--name` for human-readable names
- **Type parameters**: 
  - **Individual resource commands**: Use `--type` (clear context)
    - Sources: `hookdeck source create --type STRIPE`
    - Destinations: `hookdeck destination create --type HTTP`
    - Issue Triggers: `hookdeck issue-trigger create --type delivery`
  - **Connection creation**: Use prefixed flags to avoid ambiguity when creating inline resources
    - `--source-type STRIPE` when creating source inline
    - `--destination-type HTTP` when creating destination inline
    - This prevents confusion between source and destination types in single command
- **Authentication**: Standard patterns (`--api-key`, `--webhook-secret`, `--basic-auth`)
  - **Connection creation**: Use prefixed authentication to avoid collisions
    - `--source-webhook-secret` for source authentication
    - `--destination-api-key` for destination authentication
- **Collections**: Use comma-separated values (`--connections "a,b,c"`)
- **Booleans**: Use presence flags (`--email`, `--pagerduty`, `--force`)

### Ordered Array Configurations

For API arrays where **order matters** (e.g., rules, processing steps, middleware):

**Pattern:** Use flag position to determine array order
```bash
# Flag naming: --<category>-<type>-<property>
API: { "rules": [{"type": "retry", ...}, {"type": "filter", ...}] }
CLI: --rule-retry-strategy exponential --rule-filter-body '{...}'

# Order determined by first flag of each type
--rule-filter-body '{...}' \      # Filter is first (index 0)
  --rule-transform-name "tx1" \   # Transform is second (index 1)
  --rule-filter-headers '{...}'   # Modifies first filter rule
```

**Implementation Guidelines:**
- First occurrence of `--<category>-<type>-*` flag establishes that item's position
- Subsequent flags for same type modify the existing item (don't create new one)
- Only one item of each type allowed (per API constraints)
- Provide JSON fallback for complex scenarios: `--<category>` or `--<category>-file`

**Example: Connection Rules (5 rule types)**
```bash
# Retry → Filter → Transform execution order
hookdeck connection create \
  --rule-retry-strategy exponential --rule-retry-count 3 \
  --rule-filter-body '{"event_type":"payment"}' \
  --rule-transform-name "my-transform"

# JSON fallback for complex configurations
hookdeck connection create --rules-file rules.json
```

**Validation:**
- If any `--rule-*` flag is used, corresponding rule object is constructed
- Type-specific required fields validated (e.g., `--rule-retry-strategy` required if any `--rule-retry-*` flag present)
- JSON fallback takes precedence and ignores all individual flags

### Command Structure Standards
```bash
# Standard CRUD pattern
hookdeck <resource> <action> [resource-id] [flags]

# Examples

# Individual resource creation (clear context)
hookdeck source create --type STRIPE --webhook-secret abc123
hookdeck destination create --type HTTP --url https://api.example.com

# Connection creation with inline resources (requires prefixed flags)
hookdeck connection create \
  --source-type STRIPE --source-name "stripe-prod" \
  --source-webhook-secret "whsec_abc123" \
  --destination-type HTTP --destination-name "my-api" \
  --destination-url "https://api.example.com/webhooks"
```

### Resource command naming and plural alias
For every **resource command group** (a top-level or gateway subcommand that manages a single resource type), use the **singular** as the primary `Use` and **always add the plural as an alias**. Many users type the plural (e.g. `projects`, `connections`, `sources`); supporting both keeps the CLI discoverable and consistent.

- **Primary:** singular (`source`, `connection`, `project`)
- **Alias:** plural (`sources`, `connections`, `projects`)

Example in Cobra:
```go
Use:     "source",
Aliases: []string{"sources"},
```

When adding a new resource command group (e.g. destination, transformation), add the plural alias at the same time. Existing groups: `connection`/`connections`, `project`/`projects`, `source`/`sources`.

## 3. Conditional Validation Implementation

When `--type` parameters control other valid parameters, implement progressive validation:

### Type-Driven Validation Pattern
```go
func validateResourceFlags(flags map[string]interface{}) error {
    // Handle different validation scenarios based on command context
    
    // Individual resource creation (use --type)
    if resourceType, ok := flags["type"].(string); ok {
        return validateSingleResourceType(resourceType, flags)
    }
    
    // Connection creation with inline resources (use prefixed flags)
    if sourceType, ok := flags["source_type"].(string); ok {
        if err := validateSourceType(sourceType, flags); err != nil {
            return err
        }
    }
    if destType, ok := flags["destination_type"].(string); ok {
        if err := validateDestinationType(destType, flags); err != nil {
            return err
        }
    }
    
    return nil
}

func validateTypeA(flags map[string]interface{}) error {
    // Type-specific required/forbidden parameter validation
    if flags["required_param"] == nil {
        return errors.New("--required-param is required for TYPE_A")
    }
    if flags["forbidden_param"] != nil {
        return errors.New("--forbidden-param is not supported for TYPE_A")
    }
    return nil
}
```

### Validation Philosophy
- **Prefer API feedback.** Let the API return errors for business rules and schema (invalid type, missing auth, bad payload). Avoid duplicating API validation client-side unless it clearly improves UX or you can use the cached OpenAPI spec.
- **Client-side validation is for:** (1) clear UX wins (e.g. Cobra required flags, "no updates specified" when update is run with no flags), and (2) validation driven by the **cached OpenAPI spec** (e.g. source/connection type enum and required auth from `FetchSourceTypes()`). When the cache is used, validate type and type-specific required flags; if the spec cannot be fetched, warn and let the API validate.
- **Do not** add ad-hoc client-side schema validation that duplicates or drifts from the API. When in doubt, send the request and surface the API error.

### Create vs update request shapes
- **Check the OpenAPI spec** for required request-body fields per operation: create/upsert often require an identifier (e.g. `name`); update (PUT by id) often has **no** required body fields.
- When semantics differ, use **separate request types** (e.g. `SourceCreateRequest` vs `SourceUpdateRequest`): create/upsert structs send required fields; update structs use `omitempty` on all fields so only changed fields are sent. Never send empty strings for "unchanged" fields on update.
- For update commands, if the user supplies no update flags, **fail in the CLI** with a clear message (e.g. "no updates specified (set at least one of …)") instead of sending an empty body.

### Using the cached OpenAPI spec
- Source type enum and auth rules are available via **`pkg/cmd/sources.FetchSourceTypes()`** (fetches from the API OpenAPI URL, caches under temp with TTL). Use it for **source management** (e.g. `source create`, `source upsert`) and **connection management** (e.g. `connection create` inline source) to validate `--type` and type-specific required auth flags.
- It parses the `SourceTypeConfig<TYPE>` schemas: which types require `config.auth` (from `x-required` on the `SourceTypeConfig` oneOf entry) and which fields each type's `config.auth` requires. `validateSourceAuthFromSpec` (`pkg/cmd/source_common.go`) checks the auth flags against those fields. `x-required` also marks types whose *handshake* is required; `optionalAuthSourceTypes` lists the one that still reads as auth-required (ONFLEET).
- If `FetchSourceTypes()` fails (network, parse, or a spec with no source types), **warn and continue**—do not block the command; let the API validate. A failed or empty parse is never cached. If the given type is not in the cached enum, let the API validate.
- Prefer this over hardcoding type lists or required-auth rules so the CLI stays aligned with the API.

### Validation Layers (in order)
1. **Flag parsing validation** - Ensure flag values are correctly typed
2. **Type-specific validation** - Validate based on `--type` parameter (use cached spec when available)
3. **Cross-parameter validation** - Check relationships between parameters
4. **API** - Final authority; surface API errors to the user

### Help System Integration
Provide dynamic help text based on selected type:
```go
func getTypeSpecificHelp(command, selectedType string) string {
    // Return contextual help for the specific type
    // Show only relevant flags and their requirements
}
```

## 4. Code Organization Patterns

### Command File Structure
Each resource follows this pattern:
```
pkg/cmd/
├── resource.go              # Main command group
├── resource_list.go         # List resources with filtering
├── resource_get.go          # Get single resource details
├── resource_create.go       # Create new resources (with type validation)
├── resource_update.go       # Update existing resources
├── resource_delete.go       # Delete resources
└── resource_enable.go       # Enable/disable operations (if applicable)
```

### API Client Pattern
```
pkg/hookdeck/
├── client.go               # Base HTTP client
├── resources.go            # Resource-specific API methods
└── models.go              # API response models
```

## 5. Development Workflow

### Agent command execution (Cursor / AI)

**Strong preference:** When a command needs more than the default sandbox (network, full filesystem, real module cache, TLS to external services, `gpg-agent`, etc.), **prompt the user for permission to run that command outside the sandbox** (e.g. approve **`required_permissions: ["all"]`**, **network**, or the product’s “run outside sandbox” control)—and **execute it yourself** after approval.

- **Do not** default to “please run this in your terminal” or long copy-paste-only instructions when the environment can elevate the **same** command.
- **Do** use copy-paste or “run locally” guidance only when elevation is **refused**, **unavailable**, or the user explicitly prefers it.

This applies to **`go test`**, **`go mod download`**, **`git`**, **`gh`**, builds, and acceptance tests—not only network calls.

### Building and Testing
```bash
# Build the CLI
go build -o hookdeck .

# Run all unit tests (default packages; run from repo root)
go test ./...

# Run specific package tests
go test ./pkg/cmd/

# Run with race detection
go test -race ./...
```

### Running `go test` after code changes (required for agents)

**Whenever you change Go code in this repo, run tests from the repository root** and treat the run as failed if compilation or any test fails.

**Before pushing a code change — required** (a docs-only change needs none of this):

- **Code must be gofmt-clean.** Run `gofmt -l .`; it must print nothing. Fix with `gofmt -w <file>`. CI's unit-test job fails on any listed file.
- **Unit tests must pass.** Run `go test ./...` (and `go vet ./...`). A unit test should never fail first in CI; if one does, it was not run, or its result was not read.
- **Judge the result by the exit code, never by filtered output.** `go test ./... > /tmp/t.log 2>&1; echo exit=$?`. Tests that mock failing API calls log `level=error` lines, and piping through `head` can push the `FAIL` line out of view — a failure on your screen that you never see.
- **Run the acceptance tests for what you changed**, by tag, per `test/acceptance/README.md` — not the full suite. The full suite runs in CI; running it locally on every change is not needed.

Tests in `pkg/cmd` share the package-level `rootCmd`. Do not call cobra's `LocalFlags()` or `InheritedFlags()` from a test: both merge parents' persistent flags into the command as a side effect, and the next test in the package sees flags that are not really there. Walk `Flags()` and `PersistentFlags()` instead.

**Recommended command in Cursor (module cache + full permissions):**

```bash
cd /path/to/hookdeck-cli   # repo root containing go.mod
GOMODCACHE="$(go env GOPATH)/pkg/mod" go test ./...
```

**Prompt the user** to approve running that command **outside the sandbox** with **`required_permissions: ["all"]`** and **`["network"]`** when the module cache may need to fetch (first run or new dependencies). Plain `go test ./...` is fine on a normal developer machine where `GOMODCACHE` is unset or already populated.

**Cursor / agent environments — prompt for out-of-sandbox, fix module cache, do not skip tests**

1. **Prompt the user** for permission, then run `go test ./...` with **`required_permissions: ["all"]`** (disable sandbox for that command). Do **not** use the default sandbox for `go test` here.

2. **If you still see `no required module provides package github.com/...`**, the shell often has **`GOMODCACHE`** set to an **empty** Cursor temp directory (even with `all`). That is **not** a broken `go.mod`. **Re-run tests with an explicit cache path** (pick one):

```bash
GOMODCACHE="$(go env GOPATH)/pkg/mod" go mod download
GOMODCACHE="$(go env GOPATH)/pkg/mod" go test ./...
```

Or unset the variable so Go uses its default (`$GOPATH/pkg/mod`):

```bash
env -u GOMODCACHE go mod download
env -u GOMODCACHE go test ./...
```

Use **`go mod download`** with **`required_permissions: ["network"]` or `["all"]`** the first time the cache is cold (after **prompting** for that permission).

- **`["network"]` alone is often not enough** for `go test` because compilation still needs a **readable** module cache.
- **Prompt for out-of-sandbox / full permissions**, then re-run with **`["all"]`** and the **`GOMODCACHE`** / **`env -u`** fix above—**do not** skip tests or push the user to run commands manually unless they decline elevation.

**Acceptance tests** live under `test/acceptance/` with **build tags** (they are **not** included in plain `go test ./...`). See **`test/acceptance/README.md`** for tags, env vars, and CI parity. When you change CLI-facing behavior, **prompt for out-of-sandbox permissions** and run them the same way, with **`required_permissions: ["all"]`** (and network) when using an agent shell.

### Sandbox and permissions

Commands that need network (e.g. `git push`, `gh pr create`, `npm install`) or full system access often fail in the sandbox with **TLS/certificate errors** (e.g. `x509: OSStatus -26276`) or auth prompts. These are sandbox restrictions, not broken tooling.

**Prompt the user for permission to run outside the sandbox** (e.g. **`required_permissions: ["all"]`** or **`["network"]`**) and **re-run the same command** after they approve. See **Agent command execution** above. Only fall back to copy-pasteable “run this locally” instructions when elevation is refused or unavailable.

### Git commits (GPG)

**Always use GPG-signed commits** (`git commit -S`, or `commit.gpgsign=true` in git config). **Do not** use `--no-gpg-sign` to bypass signing.

In restricted environments, signing may fail with errors like “No agent running” or “Operation not permitted” on `~/.gnupg`. **Prompt for permission to run the commit outside the sandbox** (full permissions) so `gpg-agent` is reachable; only if that still fails, suggest the user sign from a normal local terminal. Unsigned commits should not be pushed as a shortcut.

### Linting and Formatting
```bash
# Format code
go fmt ./...

# Run linter (if available)
golangci-lint run

# Vet code
go vet ./...
```

### Local Development
```bash
# Run CLI directly during development
go run . <command>

# Example: Test login command
go run . login --help
```

### Sandbox and command execution
- **Always run tests** when changing code: **`go test ./...`** from the repo root (see **Running `go test` after code changes** above), and for CLI-facing changes, acceptance tests with the appropriate **`-tags=...`** (see `test/acceptance/README.md`). Do not skip tests to avoid failures.
- For **`go test`** in this repo, **prompt for out-of-sandbox execution** and use **`required_permissions: ["all"]`** (and **`["network"]`** when needed) so the Go module cache works (see **Running `go test` after code changes**). Same for acceptance tests that call the real API.
- When you see **TLS/certificate errors**, **`no required module provides package`** during `go test`, **permission errors** on the module cache, or similar environment-related failures, **prompt for full/out-of-sandbox permissions** and **re-run** (with **`GOMODCACHE=...`** if needed)—**do not** treat the run as passed, and **do not** default to asking the user to run the command manually unless they declined elevation.

### GitHub CLI (`gh`)
- Use the **[GitHub CLI](https://cli.github.com/) (`gh`)** to read GitHub data and perform actions from the shell: **workflow runs and job logs** (e.g. `gh run list`, `gh run view <run-id> --log-failed`, `gh run view <run-id> --job <job-id> --log`), **PRs and checks** (`gh pr view`, `gh pr checks`, `gh pr diff`), **API access** (`gh api`), and creating or updating PRs, issues, and releases.
- Install and authenticate `gh` where needed (e.g. `gh auth login`). If `gh` fails with TLS, network, or permission errors, **prompt for permission** to re-run with **network** or **all** permissions when the agent sandbox may be blocking access.

## 6. Documentation Standards

### Spelling: British prose, literal identifiers

Prose uses **British** spelling — `behaviour`, `honoured`, `recognise`, `colour`, `initialise`.
That is what the codebase already does (behaviour 19 to behavior 5, honoured 10 to 0) and what the
release notes lean towards, though they are inconsistent because this was never written down:
v2.6.0 used "behavior" and "honoured" in the same document.

**Identifiers keep their real spelling**, always. A flag, environment variable, API field, struct
tag or library symbol is a literal, not prose:

- `--color`, `NO_COLOR`, `ansi.Color()` — never `--colour`
- an API field named `behavior` stays `behavior` when quoted as a field

So a sentence can legitimately carry both: "`--color off` also suppresses the colour in piped
output." Check whether the word is something the reader types before you change its spelling.

### Command help text (Short and Long)

Use the shared helpers in **`pkg/cmd/helptext.go`** for resource commands so Short and the common part of Long are defined once and stay consistent across sources, connections, and any future resources.

- **Resource constants:** `ResourceSource`, `ResourceConnection` (singular form, e.g. "source", "connection").
- **Short (one line):** Use `ShortGet(resource)`, `ShortList(resource)`, `ShortDelete(resource)`, `ShortDisable(resource)`, `ShortEnable(resource)`, `ShortUpdate(resource)`, `ShortCreate(resource)`, `ShortUpsert(resource)` instead of literal strings.
- **Long (intro paragraph):** Use `LongGetIntro(resource)`, `LongUpdateIntro(resource)`, `LongDeleteIntro(resource)`, `LongDisableIntro(resource)`, `LongEnableIntro(resource)`, `LongUpsertIntro(resource)` for the first sentence/paragraph, then append command-specific content (e.g. Examples, extra paragraphs) in the command file.

When adding a **new resource** that follows the same CRUD/get/list/delete/disable/enable/create/upsert pattern, add a new constant (e.g. `ResourceDestination`) and use the same Short/Long intro helpers; extend `helptext.go` only when you need a new *pattern* (e.g. a new verb), not for each resource. Keep command-specific wording (e.g. "Create a connection between a source and destination", list filter descriptions) in the command file.

### Labelling something beta

**Default: no label.** A command or flag that ships in a release is supported. Do not mark it beta because it is new, lightly used, or has had no feedback from a beta release — a label on a GA command discourages the use that would build confidence, and newness is not a risk.

Label something beta **only when one of these holds:**

1. **Operational risk.** Misuse can disrupt delivery or lose data in a way the CLI cannot guard against — delivery groups is the example.
2. **A planned breaking change.** Its interface — flags, output shape, tool names or arguments — is expected to change within the next minor release, and you can say what will change.
3. **The feature it wraps is beta.** The API capability behind it is itself beta or behind a feature flag.

**Never** label for newness, low usage, missing beta-tester feedback, or doubt that it works — if it may not work, it is not ready to ship; test it more.

**When a label is justified:**

- **Label the narrowest thing** that is at risk — a flag or an output field, not the whole command.
- **Say what is unstable or risky** in the label's text. A generic "This feature is in beta" tells the reader nothing to act on.
- **Record the exit criterion** — what has to be true for the label to come off, and roughly when — at the moment the label goes on.
- **Review every label at each minor release.** A label with no exit criterion does not come off: the Event Gateway commands carried `[BETA]` from at least v2.0.0 until v3.0.3, through several GA releases.

This is separate from **beta releases** (`vX.Y.Z-beta.N`, npm `@beta`, the `hookdeck-beta` formula), which are a release channel, not a label on a command.

### Cobra Example and output for website docs

CLI content is generated for the website via `tools/generate-reference`. The generator emits usage, **arguments** (if `Annotations["cli.arguments"]` is set), flags, and the command's `Example` field. Human-injected content in the website (output examples, scenario walkthroughs, behavioral notes) is **required**—it improves docs beyond what generation provides.

- **Arguments:** For commands with positional args, set `c.Annotations["cli.arguments"]` to a JSON array of `{name, type, description, required}`. The generator emits an Arguments table before Flags. See `pkg/cmd/listen.go` for an example.
- **Example (simple output):** Add to Cobra `Example` when the output is short, generic, and helps users verify success (e.g. create, list, get). Keep it representative of actual CLI output; truncate long TUI with `...` if needed.
- **Example (complex output):** For long or scenario-specific output (e.g. dry-run, multi-step flows), add it in the website mdoc as human content immediately after the command's generated section. Split GENERATE blocks so the human section sits next to that command (see website AGENTS.md).
- **Heading level for human sections:** Use `####` (h4) for human-injected sections (e.g. dry-run output, scenario addenda) so they do not appear in the sidebar TOC. Use `###` (h3) or higher only for sections that should appear in the TOC.
- **Behavioral notes:** Add short clarifications to `Long` when they apply everywhere (e.g. "Use `--dry-run` to preview changes"; "`--disabled` shows all connections, not just disabled ones"). Longer narrative goes in the website.
- **Keep in sync:** When CLI output (success messages, TUI, error text) changes, update the website examples (CI, listen, etc.) or Cobra Example so generated docs stay accurate.

### CLI Documentation
- **REFERENCE.md**: Must include all commands with examples
- Use status indicators: ✅ Current vs 🚧 Planned
- Include realistic examples with actual API responses
- Document all flag combinations and their validation rules

### Code Documentation
- Document exported functions and types
- Include usage examples for complex functions
- Explain validation logic and type relationships
- Comment on OpenAPI schema mappings where non-obvious

## 7. Error Handling Patterns

### CLI Error Messages
```go
// Good: Specific, actionable error messages
return errors.New("--webhook-secret is required for Stripe sources")

// Good: Suggest alternatives
return fmt.Errorf("unsupported source type: %s. Supported types: STRIPE, GITHUB, HTTP", sourceType)

// Avoid: Generic or unclear messages
return errors.New("invalid configuration")
```

### API Error Handling
```go
// Handle API errors gracefully
if apiErr, ok := err.(*hookdeck.APIError); ok {
    if apiErr.StatusCode == 400 {
        return fmt.Errorf("invalid request: %s", apiErr.Message)
    }
}
```

## 8. Dependencies and External Libraries

### Core Dependencies
- **Cobra**: CLI framework - follow existing patterns
- **Viper**: Configuration management
- **Go standard library**: Prefer over external dependencies when possible

### Adding New Dependencies
1. Evaluate if functionality exists in current dependencies
2. Prefer well-maintained, standard libraries
3. Update `go.mod` and commit changes
4. Document new dependency usage patterns

## 9. Testing Guidelines

- **Always run tests** when changing code. Run **`go test ./...`** from the repo root (see **§5 Running `go test` after code changes**). For CLI-facing changes, run acceptance tests with the correct **`-tags=...`** per `test/acceptance/README.md`. **Agents:** **prompt for out-of-sandbox / full permissions**, then run `go test` with **`required_permissions: ["all"]`** (and network if needed) so the module cache works—**do not** push the user to run tests manually unless elevation is refused.
- **Create tests for new functionality.** Add unit tests for validation and business logic; add acceptance tests for flows that use the CLI as a user or agent would (success and failure paths). Acceptance tests must pass or fail—no skipping to avoid failures.

- **A fix is not done until you have reverted it and watched the test fail.** Apply the test, confirm it passes, then undo the fix and confirm the *right* test fails, then restore. A test written alongside a fix frequently passes for an unrelated reason: an audit of one release found eight fixes that could be deleted with the suite still green, two tests that failed for the wrong reason, and one that had been rewritten to assert the regression it was meant to catch. Revert one fix at a time, restore immediately, and never leave the tree non-compiling between steps.

- **Prove a filter with a negative control. "No error" is not evidence it worked.** The API silently ignores query parameters it does not support, so a dropped filter returns HTTP 200 and a full result set that looks filtered. Assert both directions: a real value returns the expected subset, and a deliberately bogus value returns zero. If both return the same rows, the filter is being discarded. The same applies to any flag whose effect you cannot see in the output — read the resource back (`get --output json`) rather than trusting a success message.

- **When a fix has several call sites, test each one separately.** A single passing test does not pin the others. One release fixed the same defect in four code paths; the third was found only after the first two were considered done.

### Acceptance Test Setup
Acceptance tests require a Hookdeck API key. See [`test/acceptance/README.md`](test/acceptance/README.md) for full details. Quick setup: create `test/acceptance/.env` with `HOOKDECK_CLI_TESTING_API_KEY=<key>`. The `.env` file is git-ignored and must never be committed.

### Acceptance tests and feature tags
Acceptance tests in `test/acceptance/` are partitioned by **feature build tags** so they can run in parallel (matrix slices plus a separate `acceptance-telemetry` job in CI; see [test/acceptance/README.md](test/acceptance/README.md)). Each `*_test.go` file must have exactly one feature tag (e.g. `//go:build connection`, `//go:build request`, `//go:build telemetry`). **Untagged test files are included in every `-tags=...` build**, including `-tags=telemetry` only, so non-telemetry tests would run in the telemetry job—do not add untagged `*_test.go` files. Use tags to balance and parallelize; same commands and env for local and CI.

### Unit Testing
- Test validation logic thoroughly
- Mock API calls for command tests
- Test error conditions and edge cases
- Include examples of valid/invalid flag combinations

### Integration Testing
- Test actual API interactions in isolated tests
- Use test fixtures for complex API responses
- Validate command output formats

## 10. Useful Commands Reference

| Command | Purpose |
|---------|---------|
| `go run . --help` | View CLI help |
| `go build -o hookdeck .` | Build CLI binary |
| `go test ./...` | All unit tests (repo root; agents: run with `required_permissions: ["all"]`) |
| `go test ./pkg/cmd/` | Test command implementations only |
| `go generate ./...` | Run code generation (if used) |
| `golangci-lint run` | Run comprehensive linting |

## 11. Common Patterns to Follow

### Idempotent Upsert Pattern

For resources that support declarative infrastructure-as-code workflows, provide `upsert` commands that create or update based on resource name:

**Command Signature:**
```bash
hookdeck <resource> upsert <name> [flags]
```

**Key Principles:**
1. **API-native idempotency**: Hookdeck PUT endpoints handle create-or-update natively when name is in request body
2. **Client-side checking ONLY for dry-run**: GET request only needed for `--dry-run` preview functionality
3. **Normal upsert flow**: Call PUT directly without checking existence (API handles it)
4. **Dual validation modes**:
   - Create mode: Requires source/destination (validated client-side before PUT)
   - Update mode: All flags optional, partial updates (API determines which mode applies)
5. **Dry-run support**: Add `--dry-run` flag to preview changes without applying
6. **Clear messaging**: Indicate whether CREATE or UPDATE will occur after API responds

**Example Implementation:**
```bash
# Create if doesn't exist
hookdeck connection upsert my-connection \
  --source-name "my-source" --source-type STRIPE \
  --destination-name "my-api" --destination-type HTTP \
  --destination-url "https://example.com"

# Update only rules (partial update)
hookdeck connection upsert my-connection \
  --rule-retry-strategy linear --rule-retry-count 5

# Preview changes before applying
hookdeck connection upsert my-connection \
  --description "New description" --dry-run

# No-op: connection exists, no flags provided (should not error)
hookdeck connection upsert my-connection
```

**Dry-Run Output Format:**
```
-- Dry Run: UPDATE --
Connection 'my-connection' (conn_123) will be updated with the following changes:
- Description: "New description"
- Rules: (ruleset will be replaced)
  - Filter: body contains '{"type":"payment"}'
```

**Implementation Strategy:**
```go
func runUpsertCommand(name string, flags Flags, dryRun bool) error {
    client := GetAPIClient()
    
    // DRY-RUN: GET request needed to show preview
    if dryRun {
        existing, err := client.GetResourceByName(name)
        if err != nil && !isNotFound(err) {
            return err
        }
        return previewChanges(existing, flags)
    }
    
    // NORMAL UPSERT: Call PUT directly, API handles idempotency
    req := buildUpsertRequest(name, flags)
    resource, err := client.UpsertResource(req)
    if err != nil {
        return err
    }
    
    // API response indicates whether CREATE or UPDATE occurred
    displayResult(resource)
    return nil
}
```

**Validation Strategy:**
- **Normal upsert**: Skip GET request, validate only required fields for create mode client-side
- **Dry-run mode**: Perform GET to fetch existing state, show diff preview
- **API validation**: Let PUT endpoint determine if operation is valid
- **Error handling**: API will return appropriate error if validation fails

**When to Use:**
- CI/CD pipelines managing webhook infrastructure
- Configuration-as-code scenarios
- Environments where idempotency is critical
- When you want to "ensure this configuration exists" rather than "create new" or "modify existing"

### Interactive Prompts
When required parameters are missing, prompt interactively:
```go
if flags.Type == "" {
    // Show available types and prompt for selection
    selectedType, err := promptForType()
    if err != nil {
        return err
    }
    flags.Type = selectedType
}
```

### Resource Reference Handling
```go
// Accept both names and IDs
func resolveResourceID(nameOrID string) (string, error) {
    // Try as ID first, then lookup by name
    if isValidID(nameOrID) {
        return nameOrID, nil
    }
    return lookupByName(nameOrID)
}
```

### Output Formatting
```go
// Support multiple output formats (when --format is implemented)
switch outputFormat {
case "json":
    return printJSON(resource)
case "yaml":
    return printYAML(resource)
default:
    return printTable(resource)
}
```

---

## CLI authentication keys (agents)

Human-facing detail: **README.md § [CLI authentication keys](README.md#cli-authentication-keys)**.

Summary for code and docs work:

- **CLI client key** — Stored as `api_key` in config after successful `hookdeck login`, `hookdeck login --cli-key`, or `hookdeck ci`. Used for `cli` API auth (`GET /cli-auth/validate`, gateway commands, `listen`, etc.).
- **Claimed** — Key linked to user + project; validate succeeds. Keys from **Event Gateway dashboard onboarding** and **Console CLI destination** setup (`hookdeck login --cli-key …` in product UI) are claimed when shown.
- **Unclaimed** — Device/browser login (`POST /cli-auth`) before sign-in completes; poll until claimed. Not the usual case for UI copy-paste `--cli-key`.
- **Project API key** — Dashboard project settings key; passed to `hookdeck ci --api-key` / `HOOKDECK_API_KEY` only. Server returns a **CI CLI client key**; do not document root hidden `--api-key` / `--cli-key` as user-facing global flags.
- **Organization API key** — `hookdeck ci --api-key` with one saves the key itself as `api_key`, plus `api_key_type = 'organization'` (`Profile.APIKeyType`, `Client.OrgAPIKey`). The mint (`POST /cli-auth/ci`) refuses it without a project header (401 `PROJECT_REQUIRED`), so `ci` tries the mint first and inspects the key (`GET /cli-auth/api-key`) only after a 401, which keeps project keys independent of the newer route. Validation of a saved organization key goes to `GET /cli-auth/api-key`, never `/cli-auth/validate` (CLI keys only). `listen` swaps it for a project-bound CLI key per run, in memory. Any code that sets `Profile.APIKey` must also set `APIKeyType`, or a CLI key gets validated as an API key.
- **Guest** — `listen` without login may call `POST /cli/guest`; separate from `--cli-key` onboarding.
- **`project list`** — Requires a user-associated CLI client key (`hookdeck login` or `hookdeck login --cli-key`) or a saved organization API key with `projects.read`. CI keys from `hookdeck ci` with a project API key, and raw Project API keys, cannot list or switch projects (acceptance: `HOOKDECK_CLI_TESTING_CLI_KEY`).

- **`outpost publish`** — The publish API requires a **Project API key** sent as a bearer token and does not accept the CLI client key stored by `hookdeck login`. It therefore has its own `--api-key` flag defaulting to `HOOKDECK_API_KEY`, in the same shape as `hookdeck ci --api-key`. Every other `hookdeck outpost` command uses the stored credentials normally. When the key is missing the command fails with its own guidance rather than a bare 401, which the generic handler would otherwise rewrite into "your API key is invalid or expired" — accurate but useless here, since the stored key is never valid for this endpoint.

### Diagnosing a key before you debug anything else

The config file cannot tell you which credential you hold — `api_key` is the field name for every CLI client key regardless of origin. When a command fails with a permission or project error, establish the key's scope first:

- `hookdeck whoami` — the active project and its type. Says "Using an organization API key" for an organization key; otherwise does **not** reveal the key's scope.
- `hookdeck project list` — succeeds only with a user-associated key. A "scoped to a single project" error means the key came from `hookdeck ci`.

A project-scoped key is bound to one project, so it also ignores any attempt to target another project. Do not chase a project-selection bug before ruling this out.

### Keys used by acceptance tests

| Env var | Kind | Used for |
|---|---|---|
| `HOOKDECK_CLI_TESTING_API_KEY` (`_2`, `_3`) | Project API key, one per slice | The default runner; exchanged via `hookdeck ci` (`getAcceptanceAPIKey` in `test/acceptance/helpers.go`) |
| `HOOKDECK_CLI_TESTING_CLI_KEY` | User-associated CLI key, an admin of the test organization | `project list` / `project use` tests, via `NewCLIRunnerWithKey`, and the `api_key` tests |

Each slice's key belongs to a **different project**, which is why tests must use unique resource names rather than assuming an empty project.
- **Redacting keys: the CLI writes single-quoted TOML.** A redaction pattern that only matches double-quoted values will print the key from `config.toml` verbatim. Match both quote styles, or avoid reading the file at all — compare by hash, and refer to variables by name. Never echo a key value, including into a log you expect only yourself to read.

---

## Issues and findings

- **Do not open a GitHub issue unless asked to.** The tracker is public. A finding you are fixing belongs in the pull request description; findings from one QA or review pass go in one pull request, and anything deferred in a single tracking issue.
- **Anything security-relevant never goes in a public issue**, pull request title or commit subject that describes the exposure: credentials, file permissions, secrets in logs, access across projects. Say so to whoever asked, and route it to a private advisory ([SECURITY.md](SECURITY.md)).
- Everything else follows **[CONTRIBUTING.md § Maintainers: where a finding goes](CONTRIBUTING.md#maintainers-where-a-finding-goes)**.

---

## Agent skills

- **Location:** Repo-specific agent skills live under **`.agents/skills/`** (e.g. `.agents/skills/hookdeck-cli-release/`). This is the cross-harness location: it is not tied to any one tool, so every agent reads the same tree.
- **Harness directories are symlinks to it:** `.claude/skills` and `.cursor/skills` both point at `../.agents/skills`. Add a symlink for any new harness rather than a new copy. Do not replace the whole `.cursor` directory with a symlink—only `skills`, so `.cursor/rules/` and similar can stay as normal files.
- **Never copy a skill into a second location.** `.agents/skills/` and a root `skills/` briefly held byte-identical copies, so a fix applied to one left the other wrong (see #336). One canonical directory, symlinks everywhere else.
- **Windows:** Git must create symlinks correctly (`core.symlinks` / Developer Mode). If symlinks are missing after clone, recreate them (`mklink /D` on Windows, or copy `.agents/skills/` into `.cursor/skills` and `.claude/skills` as a fallback).
- **Releases:** For cutting GitHub releases, tags, npm/beta publish flow, and drafting release notes, use **`.agents/skills/hookdeck-cli-release/SKILL.md`**; human-facing steps remain in **README.md § Releasing**.
- **Reviewing:** For reviewing a pull request, diff or branch, use **`.agents/skills/hookdeck-cli-review/SKILL.md`**: why a green pull request still needs its acceptance run read, where a new acceptance-test build tag has to be registered, which generated files and wire contracts break silently, which docs move with a command's surface, and what not to raise.
- **Manual QA:** For exploratory testing of the CLI against the live API, use **`.agents/skills/hookdeck-cli-manual-qa/SKILL.md`**. It carries the credential guard that keeps destructive commands inside acceptance-test projects and off your own login — use it rather than pointing a shell at a project by hand.

---

Following these guidelines ensures consistent, maintainable CLI commands that provide an excellent user experience while maintaining architectural consistency with the existing codebase.