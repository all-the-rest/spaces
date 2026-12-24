package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/all-the-rest/spaces/internal/core"
)

// assertJSONArray verifies that a JSON body (or an envelope field) is an array,
// never literal null. When empty is true it must be exactly [].
func assertJSONArray(t *testing.T, label, body, key string, empty bool) {
	t.Helper()
	body = strings.TrimSpace(body)
	field := body
	if key != "" {
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatalf("%s: invalid envelope %s: %v", label, body, err)
		}
		raw, ok := env[key]
		if !ok {
			t.Fatalf("%s: missing %s in %s", label, key, body)
		}
		field = strings.TrimSpace(string(raw))
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(field), &items); err != nil || items == nil {
		t.Fatalf("%s: expected JSON array for %q, got %s (err=%v)", label, key, body, err)
	}
	if empty && field != "[]" {
		t.Fatalf("%s: expected [] for %q, got %s", label, key, body)
	}
}

func TestEmptyListEndpointsReturnJSONArrays(t *testing.T) {
	ts, _, token := setupTestServer(t)
	host := "spaces.all-the.rest"
	get := func(path string) string {
		t.Helper()
		resp, b := doReq(t, "GET", ts.URL+path, host, token, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}

	// Configured workspaces are seeded by default; all other lists start empty.
	assertJSONArray(t, "workspaces", get("/api/v1/workspaces"), "", false)
	assertJSONArray(t, "projects", get("/api/v1/projects"), "", true)
	assertJSONArray(t, "assets", get("/api/v1/assets"), "", true)
	// setupTestServer creates an admin key, so keys is a non-empty JSON array.
	assertJSONArray(t, "keys", get("/api/v1/keys"), "", false)
	assertJSONArray(t, "groups", get("/api/v1/workspaces/all-the-rest/groups"), "", true)

	resp, b := doReq(t, "POST", ts.URL+"/api/v1/transfers/missing-blobs", host, token, map[string]any{
		"project_id": "prj_missing", "manifest": []any{},
	})
	// project_id must exist to reach the list; create one project first.
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing-blobs precondition: %d %s", resp.StatusCode, b)
	}
	resp, b = doReq(t, "POST", ts.URL+"/api/v1/projects", host, token, map[string]any{
		"workspace_id": "all-the-rest", "slug": "empty-lists", "title": "Empty Lists", "classification": "GREEN",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create project: %d %s", resp.StatusCode, b)
	}
	var pr core.Project
	if err := json.Unmarshal(b, &pr); err != nil {
		t.Fatal(err)
	}
	id := pr.ID
	assertJSONArray(t, "files", get("/api/v1/projects/"+id+"/files"), "", true)
	assertJSONArray(t, "snapshots", get("/api/v1/projects/"+id+"/snapshots"), "", true)
	assertJSONArray(t, "deployments", get("/api/v1/projects/"+id+"/deployments"), "", true)
	assertJSONArray(t, "shares", get("/api/v1/projects/"+id+"/shares"), "", true)
	assertJSONArray(t, "missing-blobs", doPostBody(t, ts.URL+"/api/v1/transfers/missing-blobs", host, token, map[string]any{
		"project_id": id, "manifest": []any{},
	}), "", true)
}

func doPostBody(t *testing.T, url, host, token string, body any) string {
	t.Helper()
	resp, b := doReq(t, "POST", url, host, token, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: %d %s", url, resp.StatusCode, b)
	}
	return string(b)
}

func TestWriteJSONNormalizesNilSlicesOnlyAtTopLevel(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, []string(nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("nil slice: expected [], got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, core.Manifest(nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("nil manifest: expected [], got %s", rec.Body.String())
	}

	// Object responses and optional null struct/envelope fields are unchanged.
	rec = httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]any{"optional": nil, "empty": []string(nil)})
	if strings.TrimSpace(rec.Body.String()) != `{"empty":[],"optional":null}` {
		t.Fatalf("envelope: unexpected %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	writeJSON(rec, http.StatusForbidden, map[string]any{"error": map[string]any{"code": "forbidden", "message": "denied"}})
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if _, ok := env["error"]; !ok {
		t.Fatalf("error envelope altered: %s", rec.Body.String())
	}
}
