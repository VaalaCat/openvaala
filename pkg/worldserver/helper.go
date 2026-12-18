package worldserver

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/telemetry"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/gin-gonic/gin"
)

var nodeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// joinTokenHash 只校验入网码的密钥部分，允许成员修改控制面地址。
func joinTokenHash(token string) string {
	_, secret, _ := strings.Cut(token, "#")
	hash := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(hash[:])
}

// controlEnvelope 编码控制面消息的信封。
func controlEnvelope(messageType string, payload any) (worldprotocol.ControlEnvelope, error) {
	// 1. 编码有载荷的消息，心跳帧只包含类型。
	envelope := worldprotocol.ControlEnvelope{Type: messageType}
	if payload == nil {
		return envelope, nil
	}
	data, err := json.Marshal(payload)
	envelope.Payload = data
	return envelope, err
}

// joinTokenInfo 返回管理员可查询的入网码状态。
func joinTokenInfo(record JoinTokenRecord) worldprotocol.JoinTokenInfo {
	// 1. 提取归属、时间和使用状态。
	return worldprotocol.JoinTokenInfo{
		ID:        record.ID,
		Owner:     record.Owner,
		Tags:      record.Tags,
		Reusable:  record.Reusable,
		UsedCount: record.UsedCount,
		ExpiresAt: record.ExpiresAt,
		RevokedAt: record.RevokedAt,
		CreatedAt: record.CreatedAt,
	}
}

// isValidAnnouncement 公告中的目标是否有合法的名称和可见性？
func isValidAnnouncement(announcement worldprotocol.NodeAnnounce) bool {
	// 1. 校验每个目标的名称和可见范围。
	for _, target := range announcement.Targets {
		if !nodeNamePattern.MatchString(target.Name) ||
			(target.Visibility != "domain" && target.Visibility != "public") {
			return false
		}
	}
	return true
}

// cloneACL 复制规则及其选择器和能力列表。
func cloneACL(rules []worldprotocol.ACLRule) []worldprotocol.ACLRule {
	// 1. 复制规则后逐条复制两侧选择器和能力列表。
	cloned := slices.Clone(rules)
	for i := range cloned {
		cloned[i].From = slices.Clone(cloned[i].From)
		cloned[i].To = slices.Clone(cloned[i].To)
		cloned[i].Capabilities = slices.Clone(cloned[i].Capabilities)
	}
	return cloned
}

// sortedACL 按优先级稳定排序规则。
func sortedACL(rules []worldprotocol.ACLRule) []worldprotocol.ACLRule {
	// 1. 对已提交的规则按优先级排序。
	slices.SortStableFunc(rules, func(a, b worldprotocol.ACLRule) int { return cmp.Compare(a.Priority, b.Priority) })
	return rules
}

// writeHTTPError 返回控制面 HTTP 错误。
func writeHTTPError(c *gin.Context, status int, message string) {
	// 1. 使用统一的错误响应结构。
	c.JSON(status, gin.H{"error": message})
}

// writeStoreError 记录控制面存储错误并回复客户端。
func writeStoreError(c *gin.Context, err error) {
	// 1. 记录内部错误并返回通用错误响应。
	telemetry.GetLogger(c.Request.Context()).Warn("world control request failed", "error", err)
	writeHTTPError(c, http.StatusInternalServerError, "world control request failed")
}

func writeAdminResponse(c *gin.Context, status int, value any, err error) {
	var invalid *worldprotocol.InvalidAdminRequestError
	switch {
	case errors.As(err, &invalid):
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_arguments", "error": err.Error()})
	case errors.Is(err, worldprotocol.ErrDomainKeyConflict):
		c.JSON(http.StatusConflict, gin.H{"code": "world_domain_name_taken", "error": err.Error()})
	case err != nil:
		writeStoreError(c, err)
	case status == http.StatusNoContent:
		c.Status(status)
	default:
		c.JSON(status, value)
	}
}
