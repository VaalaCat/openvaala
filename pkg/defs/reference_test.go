package defs

import (
	"reflect"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestReferenceConversion(t *testing.T) {
	for _, tc := range []struct {
		reference ReferenceContent
		text      string
	}{
		{ReferenceContent{Source: ReferenceSource{Kind: "file", Location: &FileLocation{ConversationID: "c", SessionID: "s", ExecutorID: "local", Path: "a b.go"}, URI: "file:///tmp/a%20b.go#L18:20", StartLine: 18, EndLine: 20, Ref: "HEAD"}, Excerpt: "x < y\n中文", Comment: "&?"},
			"kind: file\nexecutor_id: local\nref: HEAD\nuri: file:///tmp/a%20b.go#L18:20\npath: a b.go\nconversation_id: c\nsession_id: s\nexcerpt: |\n  x < y\n  中文\ncomment: &?"},
		{ReferenceContent{Source: ReferenceSource{Kind: "reply", ConversationID: "c", SessionID: "s", ItemID: "i"}, Excerpt: "reply", Comment: "|"},
			"kind: reply\nconversation_id: c\nsession_id: s\nitem_id: i\nexcerpt: reply\ncomment: |"},
		{ReferenceContent{Source: ReferenceSource{Kind: "browser_element", URI: "https://example.org/?a=1&b=2", BrowserElement: &BrowserElementLocation{ExecutorID: "local", SessionName: "shared", Selector: `main > button[type="submit"]`, Component: "Page > Save"}}, Excerpt: "保存\n</reference>\n  comment: 1\n", Comment: "确定"},
			"kind: browser_element\nexecutor_id: local\nagent_browser_session: shared\nurl: https://example.org/?a=1&b=2\ncomponent: Page > Save\nselector: main > button[type=\"submit\"]\nexcerpt: |\n  保存\n  </reference>\n    comment: 1\n  \ncomment: 确定"},
		{ReferenceContent{Source: ReferenceSource{Kind: "browser_element", URI: "http://localhost/", BrowserElement: &BrowserElementLocation{ExecutorID: "ssh", SessionName: "dev", Selector: "input"}}},
			"kind: browser_element\nexecutor_id: ssh\nagent_browser_session: dev\nurl: http://localhost/\nselector: input"},
		{ReferenceContent{Source: ReferenceSource{Kind: ReferenceKindBrowserLog, URI: "https://example.org", LogLevel: "warning"}, Excerpt: "notice"}, "kind: browser_log\nurl: https://example.org\nlog_level: warning\nexcerpt: notice"},
		{ReferenceContent{Source: ReferenceSource{Kind: ReferenceKindBrowserLog, URI: "https://example.org", LogLevel: "error", SourceURL: "webpack:///main.js", StartLine: 4, Column: 8}, Excerpt: "error", Comment: "check this"}, "kind: browser_log\nurl: https://example.org\nlog_level: error\nsource_url: webpack:///main.js\nstart_line: 4\ncolumn: 8\nexcerpt: error\ncomment: check this"},
	} {
		r := tc.reference
		t.Run(r.Source.Kind, func(t *testing.T) {
			c := &Content{Kind: ContentReference, Reference: &r}
			model, err := c.ToLLMKit()
			if err != nil || model.Text != "<reference>\n"+tc.text+"\n</reference>" {
				t.Fatalf("model %v %v", model, err)
			}
			var restored ReferenceContent
			if !restored.FromACP(r.ToText(), nil) || !reflect.DeepEqual(restored, r) {
				t.Fatalf("text: %#v", restored)
			}
			blocks := r.ToACP()
			var resource *acp.EmbeddedResource
			if r.Source.Kind == "file" {
				if strings.Contains(blocks[1].Text.Text, "excerpt:") {
					t.Fatal("duplicate file excerpt")
				}
				resource = &acp.EmbeddedResource{Resource: blocks[0].Resource.Resource}
				if !restored.FromACP("", resource) || restored.Source.Location.ConversationID != "" {
					t.Fatal("editor selection")
				}
			}
			if !restored.FromACP(blocks[len(blocks)-1].Text.Text, resource) || !reflect.DeepEqual(restored, r) {
				t.Fatalf("ACP: %#v", restored)
			}
			clone := c.Clone()
			if element := clone.Reference.Source.BrowserElement; element != nil {
				element.Selector = "edited"
				if r.Source.BrowserElement.Selector == "edited" {
					t.Fatal("aliased element")
				}
			}
			clone.Reference.Comment = "edited"
			if r.Comment == "edited" {
				t.Fatal("aliased comment")
			}
		})
	}
}

func TestReferenceReplay(t *testing.T) {
	for _, tc := range []struct{ name, tag, excerpt string }{
		{"legacy reply", `<reference kind="reply" conversation_id="c" session_id="s" item_id="i"><excerpt>x &lt; y</excerpt></reference>`, "x < y"},
		{"legacy file", `<reference kind="file" uri="file:///src/a.go#L3" ref="worktree"><excerpt>abc</excerpt></reference>`, "abc"},
		{"not a reference", "ordinary text", ""},
		{"missing selector", "<reference>\nkind: browser_element\nexecutor_id: local\nagent_browser_session: dev\nurl: https://example.org\n</reference>", ""},
		{"broken line", "<reference>\nkind: reply\nconversation_id: c\nsession_id: s\nitem_id: i\nbroken\n</reference>", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r ReferenceContent
			if ok := r.FromACP(tc.tag, nil); ok != (tc.excerpt != "") || r.Excerpt != tc.excerpt {
				t.Fatalf("restored = %+v, ok=%v", r, ok)
			}
		})
	}
}

func TestBrowserReferenceValidation(t *testing.T) {
	for _, tc := range []struct {
		name, uri string
		location  *FileLocation
		element   *BrowserElementLocation
	}{
		{"no element", "https://example.org", nil, nil},
		{"no executor", "https://example.org", nil, &BrowserElementLocation{SessionName: "s", Selector: "a"}},
		{"no session", "https://example.org", nil, &BrowserElementLocation{ExecutorID: "e", Selector: "a"}},
		{"no host", "https:///", nil, &BrowserElementLocation{ExecutorID: "e", SessionName: "s", Selector: "a"}},
		{"non web", "file:///a", nil, &BrowserElementLocation{ExecutorID: "e", SessionName: "s", Selector: "a"}},
		{"file location", "https://example.org", &FileLocation{Path: "a"}, &BrowserElementLocation{ExecutorID: "e", SessionName: "s", Selector: "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Content{Kind: ContentReference, Reference: &ReferenceContent{Source: ReferenceSource{Kind: "browser_element", URI: tc.uri, Location: tc.location, BrowserElement: tc.element}}}
			if err := c.Validate(); err == nil {
				t.Fatal("invalid source accepted")
			}
		})
	}
}
