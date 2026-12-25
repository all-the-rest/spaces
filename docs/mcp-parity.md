# MCP parity gate

Every functional REST capability in Spaces must also be reachable through MCP.
The gate is a deterministic Go test (`internal/parity`) wired into CI as the
`MCP parity gate` step of the `go` job:

```sh
go test ./internal/parity -run TestMCPParity -v
```

## How it works

`internal/parity/parity.go` parses source with `go/parser` (standard library
only; no imports of `httpapi`, `mcp`, or `core`, so there are no import cycles
and no application code runs during the check):

- `extractRESTRoutes` walks `restHandler()` in `internal/httpapi/rest.go` and
  collects `"METHOD /path"` keys from these supported registration forms:
  - `get("/path", ...)` (implicit `GET`)
  - `mut("METHOD", "/path", ...)`
  - direct `m.HandleFunc("METHOD /path", ...)` inside `restHandler()`

  Constant string concatenation is folded; routes are sorted for deterministic
  output. Introducing a new registration helper in `restHandler()` requires
  updating `extractRESTRoutes` so its routes are not missed by the gate.
- `extractMCPTools` walks `internal/mcp/server.go` and collects `Name` from
  tool catalog literals that carry string-literal `Name`, `Description`, and
  `Scope` fields. This skips `mcpsdk.Implementation{Name: "spaces", ...}` and
  other non-tool literals. Tool order follows declaration order.
- `checkParity(routes, tools, mapping, exemptions)` compares both sets.

`internal/parity/parity_test.go` holds the explicit `REST route -> MCP tool(s)`
mapping (`restRouteMapping`) and the narrowly scoped exemption list
(`routeExemptions`), plus `TestMCPParity` and regression tests for the check
itself (including AST fixtures and in-memory simulations of a new REST route
and a renamed MCP tool).

## Violations

`checkParity` reports all violations at once, one per line:

| Condition | Message |
|---|---|
| Route has neither mapping nor exemption | `REST route X has no MCP tool mapping` |
| Mapped tool list is empty | `REST route X has an empty MCP tool mapping` |
| Mapping points to a tool absent from the catalog | `REST route X maps to MCP tool Y, which is absent from the MCP catalog` |
| Mapping key is no longer a registered route | `stale mapping for REST route X (no longer registered)` |
| Exemption key is no longer a registered route | `stale exemption for REST route X (no longer registered)` |
| Exemption has an empty rationale | `exemption for REST route X has no rationale` |
| Route is both mapped and exempted | `REST route X is both mapped and exempted` |
| Duplicate tool name in catalog | `duplicate MCP tool name Y (N definitions)` |
| Tool is not referenced by any mapping | `MCP tool Y has no REST route mapping` |

The last rule enforces bidirectional parity: adding an MCP tool without the
corresponding REST capability (or mapping) also fails the gate. Every key in
`restRouteMapping` and `routeExemptions` must match a registered REST route;
stale entries are reported as violations.

## Mapping and exemption rules

- One REST route may map to several MCP tools (e.g. `GET /projects` covers
  `list_projects` and `search_projects`; `PUT /projects/{id}/files` covers
  `write_files`, `move_files`, and `delete_files`). One MCP tool may cover
  several routes (e.g. the binary transfer control-plane routes).
- Exemptions are only for endpoints that are **not** MCP capabilities:
  browser-auth/bootstrap endpoints (`/keys`, `/setup-link`), the static
  `GET /openapi.yaml` document, and single-use capability URLs issued by MCP
  transfer tools (`PUT /transfers/upload/{token}`,
  `GET /transfers/download/{token}`). Auth/OIDC/OAuth/health endpoints in
  `internal/httpapi/server.go` are outside `restHandler()` and therefore not
  part of this route set.
- Every exemption must carry a one-line rationale and must be kept minimal.
  A functional REST route must get an MCP tool/mapping, not an exemption.

## Updating the gate

1. Adding a REST route in `internal/httpapi/rest.go`: add an entry to
   `restRouteMapping` pointing at the MCP tool exposing the same capability.
   If no such tool exists, implement it in `internal/mcp/server.go` (and add
   its name to the mapping) or explicitly justify an exemption in
   `routeExemptions` under the rules above.
2. Adding/renaming/removing an MCP tool in `internal/mcp/server.go`: update
   `restRouteMapping` so every declared tool remains referenced and no mapping
   points at a missing tool.
3. Removing a REST route: remove its `restRouteMapping` or `routeExemptions`
   entry; stale mappings and exemptions fail the gate.
4. Run `go test ./internal/parity -run TestMCPParity -v` locally before
   pushing. CI runs the same command; `go test -race ./...` also runs it.
