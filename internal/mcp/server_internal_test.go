package mcp

import "testing"

// Regression: ChatGPT rejects MCP tool schemas carrying an empty
// "required":[] (reported for get_storage_stats). Empty-required schemas
// must omit the keyword entirely, and any present required list must be
// non-empty and name declared properties.
func TestToolSchemasOmitEmptyRequired(t *testing.T) {
	emptyInput := map[string]bool{}
	for _, tool := range buildCatalog(nil) {
		props, _ := tool.Input["properties"].(map[string]any)
		if raw, ok := tool.Input["required"]; ok {
			required, _ := raw.([]string)
			if len(required) == 0 {
				t.Fatalf("%s: schema carries empty required list: %v", tool.Name, tool.Input)
			}
			for _, name := range required {
				if _, declared := props[name]; !declared {
					t.Fatalf("%s: required property %q is not declared", tool.Name, name)
				}
			}
		} else {
			emptyInput[tool.Name] = len(props) == 0
		}
	}
	for _, name := range []string{"get_storage_stats", "garbage_collect"} {
		if _, ok := emptyInput[name]; !ok {
			t.Fatalf("%s: expected a no-required schema in catalog", name)
		}
	}
}
