package world

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

func testNodeIdentity(t *testing.T) worldpeer.NodeIdentity {
	t.Helper()
	// 1. 在独立目录生成测试节点身份。
	id, err := worldpeer.LoadOrCreateIdentity(filepath.Join(t.TempDir(), "world", "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRegisterNode(t *testing.T) {
	for _, code := range []string{"valid", "expired"} {
		t.Run(code, func(t *testing.T) {
			id := testNodeIdentity(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req worldprotocol.RegisterNodeRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeName != "one" || len(req.Signature) == 0 || r.URL.Path != "/world/v1/nodes/register" {
					t.Errorf("register: %+v %v", req, err)
				}
				if req.JoinToken != "valid" {
					http.Error(w, "world_join_token_invalid", http.StatusForbidden)
					return
				}
				json.NewEncoder(w).Encode(worldprotocol.RegisterNodeResponse{NodeName: "one", NodeID: id.NodeID, Domain: "team"})
			}))
			defer server.Close()
			result, err := RegisterNode(t.Context(), id, server.URL, "one", code)
			if code == "valid" {
				if err != nil || result.Domain != "team" {
					t.Fatal(result, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "world_join_token_invalid") {
				t.Fatal(err)
			}
		})
	}
}
