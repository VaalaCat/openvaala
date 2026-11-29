package worldserver

import (
	"strings"
	"testing"
)

func TestACL(t *testing.T) {
	office := NodeRecord{
		NodeName: "office",
		Owner:    "alice",
		Tags:     []string{"work"},
	}
	home := NodeRecord{
		NodeName: "home",
		Owner:    "alice",
	}
	partner := NodeRecord{
		NodeName: "partner",
		Owner:    "bob",
		Tags:     []string{"trusted"},
	}
	allowTagged := ACLRule{
		Priority: 10,
		From:     []string{"tag:work"},
		To:       []string{"node:partner", "tag:other"},
		Action:   "allow",
	}
	denyPartners := ACLRule{
		Priority: 20,
		From:     []string{"owner:*"},
		To:       []string{"owner:bob"},
		Action:   "deny",
	}
	denyAll := ACLRule{
		From:   []string{"*"},
		To:     []string{"*"},
		Action: "deny",
	}
	for _, tt := range []struct {
		name  string
		to    NodeRecord
		rules []ACLRule
		// allowed 是否放行测试请求？
		allowed bool
		index   int
	}{
		{
			name:    "same owner",
			index:   -1,
			to:      home,
			allowed: true,
		},
		{
			name:  "different owners",
			index: -1,
			to:    partner,
		},
		{
			name:    "first matching rule wins",
			to:      partner,
			rules:   []ACLRule{denyPartners, allowTagged},
			allowed: true,
		},
		{
			name:  "explicit deny wins over same owner",
			to:    home,
			rules: []ACLRule{denyAll},
		},
		{
			name:  "explicit deny wins over later allow",
			to:    partner,
			rules: []ACLRule{allowTagged, denyAll},
		},
		{name: "no matching rule", to: home, rules: []ACLRule{allowTagged}, allowed: true, index: -1},
		{
			name: "second matching rule", to: home,
			rules:   []ACLRule{allowTagged, {Priority: 20, From: []string{"owner:alice"}, To: []string{"*"}, Action: "allow"}},
			allowed: true, index: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 检查有序规则的首条匹配结果。
			if got, index := isAllowedByACL(sortedACL(tt.rules), office, tt.to); got != tt.allowed || index != tt.index {
				t.Fatalf("ACL = (%t, %d), want (%t, %d)", got, index, tt.allowed, tt.index)
			}
		})
	}
}

func TestACLCapabilities(t *testing.T) {
	message, control := ACLCapabilityMessage, ACLCapabilityControl
	blankAllow := ACLRule{From: []string{"*"}, To: []string{"*"}, Action: "allow"}
	blankDeny := ACLRule{From: []string{"*"}, To: []string{"*"}, Action: "deny"}
	allowControl := ACLRule{From: []string{"*"}, To: []string{"*"}, Action: "allow", Capabilities: []string{control}}
	denyControl := ACLRule{From: []string{"*"}, To: []string{"*"}, Action: "deny", Capabilities: []string{control}}
	denyMessage := ACLRule{From: []string{"*"}, To: []string{"*"}, Action: "deny", Capabilities: []string{message}}
	for _, tt := range []struct {
		name                     string
		fromOwner, toOwner       string
		rules                    []ACLRule
		wantMessage, wantControl bool
		messageRuleIndex         int
	}{
		{name: "same owner defaults to message and control", fromOwner: "alice", toOwner: "alice", wantMessage: true, wantControl: true, messageRuleIndex: -1},
		{name: "different owners default to denial", fromOwner: "alice", toOwner: "bob", messageRuleIndex: -1},
		{name: "empty owners have no default access", messageRuleIndex: -1},
		{name: "unscoped allow grants message", fromOwner: "alice", toOwner: "bob", rules: []ACLRule{blankAllow}, wantMessage: true},
		{name: "unscoped allow leaves same-owner control fallback in effect", fromOwner: "alice", toOwner: "alice", rules: []ACLRule{blankAllow}, wantMessage: true, wantControl: true},
		{name: "unscoped deny blocks both", fromOwner: "alice", toOwner: "alice", rules: []ACLRule{blankDeny}},
		{name: "message deny blocks a later control allow", fromOwner: "alice", toOwner: "alice", rules: []ACLRule{denyMessage, allowControl}},
		{name: "control allow also grants message", fromOwner: "alice", toOwner: "bob", rules: []ACLRule{allowControl}, wantMessage: true, wantControl: true},
		{name: "control deny leaves message evaluation independent", fromOwner: "alice", toOwner: "bob", rules: []ACLRule{denyControl, allowControl}, wantMessage: true, messageRuleIndex: 1},
		{name: "unscoped allow skips to the next rule for control", fromOwner: "alice", toOwner: "bob", rules: []ACLRule{blankAllow, allowControl}, wantMessage: true, wantControl: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 核对同一方向的发信许可、命中下标和控制许可。
			from, to := NodeRecord{Owner: tt.fromOwner}, NodeRecord{Owner: tt.toOwner}
			if allowed, index := isAllowedByACL(tt.rules, from, to); allowed != tt.wantMessage || index != tt.messageRuleIndex {
				t.Errorf("message ACL = (%t, %d), want (%t, %d)", allowed, index, tt.wantMessage, tt.messageRuleIndex)
			}
			if allowed, _ := isCapabilityAllowedByACL(tt.rules, from, to, control); allowed != tt.wantControl {
				t.Errorf("control ACL = %t, want %t", allowed, tt.wantControl)
			}
		})
	}
}

func TestValidateACLCapabilities(t *testing.T) {
	for _, tt := range []struct {
		name         string
		capabilities []string
		wantError    string
	}{
		{name: "omitted"},
		{name: "message and control", capabilities: []string{ACLCapabilityMessage, ACLCapabilityControl}},
		{name: "unknown", capabilities: []string{ACLCapabilityMessage, "inspect"}, wantError: "invalid acl capability"},
		{name: "empty value", capabilities: []string{""}, wantError: "invalid acl capability"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// 1. 校验提交的能力列表。
			err := validateACL([]ACLRule{{From: []string{"*"}, To: []string{"*"}, Action: "allow", Capabilities: tt.capabilities}})
			if tt.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("validateACL = %v, want %q", err, tt.wantError)
			}
		})
	}
}
