package peer

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestSelectRelayInstances(t *testing.T) {
	data, err := os.ReadFile("testdata/relay-hrw.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Key           string
		Instances, Selected []string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			key, err := base64.RawURLEncoding.DecodeString(tc.Key)
			if err != nil {
				t.Fatal(err)
			}
			if got := SelectRelayInstances(tc.Instances, key); !slices.Equal(got, tc.Selected) {
				t.Fatalf("selected %v, want %v", got, tc.Selected)
			}
		})
	}
	if !slices.Contains(cases[3].Selected, cases[2].Selected[1]) {
		t.Fatal("removing the first instance must retain the second choice")
	}
}

// TestRedactURL 检查 URL 中认证信息的移除。
func TestRedactURL(t *testing.T) {
	// 1. 准备普通、userinfo、query、fragment 和无效 URL。
	tests := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "plain_url_unchanged",
			url:  "ws://127.0.0.1:8080/api/v1/openvaala",
			want: "ws://127.0.0.1:8080/api/v1/openvaala",
		},
		{
			name: "userinfo_dropped",
			url:  "ws://user:SECRET@host:8080/api",
			want: "ws://host:8080/api",
		},
		{
			name: "query_and_fragment_dropped",
			url:  "wss://host/api?token=SECRET#frag",
			want: "wss://host/api",
		},
		{
			name: "empty_query_marker_dropped",
			url:  "ws://host/api?",
			want: "ws://host/api",
		},
		{
			name: "unparsable_hidden",
			url:  "ws://127.0.0.1:bad/api?token=SECRET",
			want: "<unparsable url>",
		},
	}
	// 2. 逐项清理 URL，核对不含秘密信息且保留预期地址。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactURL(tt.url); got != tt.want {
				t.Fatalf("RedactURL(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}
