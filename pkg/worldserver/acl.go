package worldserver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
)

// isAllowedByACL 当前规则是否允许来源节点向目标节点发信，命中了哪条规则？
func isAllowedByACL(rules []worldprotocol.ACLRule, from, to NodeRecord) (allowed bool, ruleIndex int) {
	// 1. 管理矩阵按发信权限返回命中规则。
	return isCapabilityAllowedByACL(rules, from, to, worldprotocol.ACLCapabilityMessage)
}

// isCapabilityAllowedByACL 来源节点是否有权对目标节点使用该能力，命中了哪条规则？
func isCapabilityAllowedByACL(rules []worldprotocol.ACLRule, from, to NodeRecord, capability string) (allowed bool, ruleIndex int) {
	// 1. 控制权限要求同方向允许发信。
	if capability == worldprotocol.ACLCapabilityControl {
		if allowed, index := isAllowedByACL(rules, from, to); !allowed {
			return false, index
		}
	}

	// 2. 按优先级采用首条匹配来源、目标和能力的规则。
	for index, rule := range rules {
		if !isACLSelectorMatched(rule.From, from) || !isACLSelectorMatched(rule.To, to) {
			continue
		}
		allow := rule.Action == "allow"
		if len(rule.Capabilities) == 0 {
			if !allow || capability == worldprotocol.ACLCapabilityMessage {
				return allow, index
			}
			continue
		}
		if slices.Contains(rule.Capabilities, capability) ||
			(allow && capability == worldprotocol.ACLCapabilityMessage && slices.Contains(rule.Capabilities, worldprotocol.ACLCapabilityControl)) {
			return allow, index
		}
	}

	// 3. 默认允许归属相同且有明确归属的节点使用该能力。
	return from.Owner != "" && from.Owner == to.Owner, -1
}

// isACLSelectorMatched 节点是否命中任一选择器？
func isACLSelectorMatched(selectors []string, node NodeRecord) bool {
	// 1. 按选择器匹配节点名称、归属或标签。
	for _, selector := range selectors {
		if selector == "*" {
			return true
		}
		field, value, _ := strings.Cut(selector, ":")
		switch field {
		case "owner":
			if value == "*" || value == node.Owner {
				return true
			}
		case "tag":
			if slices.Contains(node.Tags, value) {
				return true
			}
		case "node":
			if value == node.NodeName {
				return true
			}
		}
	}
	return false
}

// validateACL 校验规则中的操作、能力和选择器。
func validateACL(rules []worldprotocol.ACLRule) error {
	// 1. 逐条检查操作、能力和两侧的非空选择器列表。
	for i, rule := range rules {
		if rule.Action != "allow" && rule.Action != "deny" {
			return fmt.Errorf("ACL rule %d has an invalid action", i+1)
		}
		for _, capability := range rule.Capabilities {
			if capability != worldprotocol.ACLCapabilityMessage && capability != worldprotocol.ACLCapabilityControl {
				return fmt.Errorf("ACL rule %d: invalid acl capability %q", i+1, capability)
			}
		}
		if len(rule.From) == 0 || len(rule.To) == 0 {
			return fmt.Errorf("ACL rule %d requires from and to selectors", i+1)
		}
		for _, selectors := range [][]string{rule.From, rule.To} {
			for _, selector := range selectors {
				if selector == "*" {
					continue
				}
				field, value, _ := strings.Cut(selector, ":")
				if value == "" || (field != "owner" && field != "tag" && field != "node") {
					return fmt.Errorf("ACL rule %d has an invalid selector %q", i+1, selector)
				}
			}
		}
	}
	return nil
}
