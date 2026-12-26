package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// RegisterNode 用节点身份向控制面注册，返回控制面确认的节点名和域。
func RegisterNode(ctx context.Context, identity worldpeer.NodeIdentity, serverURL, nodeName, joinToken string) (worldprotocol.RegisterNodeResponse, error) {
	var result worldprotocol.RegisterNodeResponse
	req := worldprotocol.RegisterNodeRequest{NodeName: nodeName, JoinToken: joinToken, SignPublic: identity.SignPublic, BoxPublic: identity.BoxPublic}
	signature, err := identity.Sign(worldprotocol.RegisterSignBytes(req))
	if err != nil {
		return result, err
	}
	req.Signature = signature
	payload, err := json.Marshal(req)
	if err != nil {
		return result, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(serverURL, "/")+"/world/v1/nodes/register", bytes.NewReader(payload))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return result, err
		}
		return result, fmt.Errorf("world request: %s %s", response.Status, bytes.TrimSpace(body))
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return result, err
	}
	if result.NodeID != identity.NodeID || result.NodeName != nodeName || result.Domain == "" {
		return result, errors.New("invalid world registration response")
	}
	return result, nil
}
