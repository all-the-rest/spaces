// Package parity provides deterministic, AST-based REST/MCP parity checks.
// It uses only the Go standard library and never imports httpapi or mcp, so it
// cannot introduce import cycles or execute application code during analysis.
package parity

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// extractRESTRoutes parses the source of internal/httpapi/rest.go and returns
// every route registered in restHandler() as "METHOD /path" keys. It covers
// the local get/mut closures as well as direct m.HandleFunc registrations.
func extractRESTRoutes(src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "rest.go", src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse REST source: %w", err)
	}

	handler := findFuncDecl(file, "restHandler")
	if handler == nil || handler.Body == nil {
		return nil, fmt.Errorf("restHandler function not found")
	}

	seen := make(map[string]bool)
	var routes []string
	add := func(method, path string) {
		method = strings.ToUpper(method)
		if method == "" || !strings.HasPrefix(path, "/") {
			return
		}
		key := method + " " + path
		if !seen[key] {
			seen[key] = true
			routes = append(routes, key)
		}
	}

	ast.Inspect(handler.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 1 {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			switch fn.Name {
			case "get": // get("/path", ...) -> GET /path
				if len(call.Args) >= 2 {
					if path, ok := stringExpr(call.Args[0]); ok {
						add("GET", path)
					}
				}
			case "mut": // mut("METHOD", "/path", ...)
				if len(call.Args) >= 3 {
					method, okMethod := stringExpr(call.Args[0])
					path, okPath := stringExpr(call.Args[1])
					if okMethod && okPath {
						add(method, path)
					}
				}
			}
		case *ast.SelectorExpr: // m.HandleFunc("METHOD /path", ...)
			if fn.Sel.Name == "HandleFunc" {
				if pat, ok := stringExpr(call.Args[0]); ok {
					if method, path, found := strings.Cut(pat, " "); found {
						add(method, path)
					}
				}
			}
		}
		return true
	})

	sort.Strings(routes)
	return routes, nil
}

// extractMCPTools parses the source of internal/mcp/server.go and returns the
// names of tool catalog entries in declaration order. A tool entry is a struct
// literal carrying string-literal Name, Description and Scope fields; this
// skips mcpsdk.Implementation and other non-tool literals.
func extractMCPTools(src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "server.go", src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse MCP source: %w", err)
	}

	var tools []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		var name, description, scope string
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			val, ok := stringExpr(kv.Value)
			if !ok {
				continue
			}
			switch key.Name {
			case "Name":
				name = val
			case "Description":
				description = val
			case "Scope":
				scope = val
			}
		}
		if name != "" && description != "" && scope != "" {
			tools = append(tools, name)
		}
		return true
	})
	return tools, nil
}

func stringExpr(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		left, okLeft := stringExpr(e.X)
		right, okRight := stringExpr(e.Y)
		return left + right, okLeft && okRight
	default:
		return "", false
	}
}

func findFuncDecl(file *ast.File, name string) *ast.FuncDecl {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

// checkParity validates bidirectional coverage between REST routes and MCP
// tools. mapping relates a REST route to one or more MCP tools that expose the
// same functionality; exemptions maps a REST route to its justification.
// Every mapping and exemption key must match a registered REST route, every
// mapped tool must exist in the catalog, and every declared tool must be
// referenced by some mapping.
func checkParity(routes, tools []string, mapping map[string][]string, exemptions map[string]string) []string {
	routeSet := make(map[string]bool, len(routes))
	for _, route := range routes {
		routeSet[route] = true
	}

	toolCount := make(map[string]int, len(tools))
	for _, tool := range tools {
		toolCount[tool]++
	}

	referenced := make(map[string]bool, len(tools))
	var violations []string

	for _, route := range routes {
		mappedTools, mapped := mapping[route]
		rationale, exempted := exemptions[route]
		if mapped && exempted {
			violations = append(violations, fmt.Sprintf("REST route %s is both mapped and exempted", route))
		}
		if !mapped && !exempted {
			violations = append(violations, fmt.Sprintf("REST route %s has no MCP tool mapping", route))
			continue
		}
		if exempted && strings.TrimSpace(rationale) == "" {
			violations = append(violations, fmt.Sprintf("exemption for REST route %s has no rationale", route))
		}
		if mapped && len(mappedTools) == 0 {
			violations = append(violations, fmt.Sprintf("REST route %s has an empty MCP tool mapping", route))
		}
		for _, tool := range mappedTools {
			referenced[tool] = true
			if toolCount[tool] == 0 {
				violations = append(violations, fmt.Sprintf("REST route %s maps to MCP tool %s, which is absent from the MCP catalog", route, tool))
			}
		}
	}

	mappingKeys := make([]string, 0, len(mapping))
	for route := range mapping {
		mappingKeys = append(mappingKeys, route)
	}
	sort.Strings(mappingKeys)
	for _, route := range mappingKeys {
		if !routeSet[route] {
			violations = append(violations, fmt.Sprintf("stale mapping for REST route %s (no longer registered)", route))
		}
	}

	exemptionKeys := make([]string, 0, len(exemptions))
	for route := range exemptions {
		exemptionKeys = append(exemptionKeys, route)
	}
	sort.Strings(exemptionKeys)
	for _, route := range exemptionKeys {
		if !routeSet[route] {
			violations = append(violations, fmt.Sprintf("stale exemption for REST route %s (no longer registered)", route))
		}
	}

	reportedDuplicates := make(map[string]bool)
	for _, tool := range tools {
		if toolCount[tool] > 1 && !reportedDuplicates[tool] {
			reportedDuplicates[tool] = true
			violations = append(violations, fmt.Sprintf("duplicate MCP tool name %s (%d definitions)", tool, toolCount[tool]))
		}
	}

	seenTools := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if seenTools[tool] {
			continue
		}
		seenTools[tool] = true
		if !referenced[tool] {
			violations = append(violations, fmt.Sprintf("MCP tool %s has no REST route mapping", tool))
		}
	}
	return violations
}
