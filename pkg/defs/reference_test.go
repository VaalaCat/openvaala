package defs

import (
	acp "github.com/coder/acp-go-sdk"
	"reflect"
	"testing"
)

func TestReferenceConversion(t *testing.T) {
	for _, r := range []ReferenceContent{
		{Source: ReferenceSource{Kind: "file", Location: &FileLocation{ConversationID: "c", SessionID: "s", ExecutorID: "local", Path: "a b.go"}, URI: "file:///tmp/a%20b.go#L18:20", StartLine: 18, EndLine: 20, Ref: "HEAD"}, Excerpt: "x < y\n中文", Comment: "&?"},
		{Source: ReferenceSource{Kind: "reply", ConversationID: "c", SessionID: "s", ItemID: "i"}, Excerpt: "reply", Comment: "why?"},
	} {
		t.Run(r.Source.Kind, func(t *testing.T) {
			c := &Content{Kind: ContentReference, Reference: &r}
			model, err := c.ToLLMKit()
			if err != nil || model.Text != r.ToText() {
				t.Fatalf("model %v %v", model, err)
			}
			var restored ReferenceContent
			if !restored.FromACP(r.ToText(), nil) || !reflect.DeepEqual(restored, r) {
				t.Fatalf("text: %#v", restored)
			}
			blocks := r.ToACP()
			var resource *acp.EmbeddedResource
			if r.Source.Kind == "file" {
				resource = &acp.EmbeddedResource{Resource: blocks[0].Resource.Resource}
				if !restored.FromACP("", resource) || restored.Source.Location.ConversationID != "" {
					t.Fatal("editor selection")
				}
			}
			if !restored.FromACP(blocks[len(blocks)-1].Text.Text, resource) || !reflect.DeepEqual(restored, r) {
				t.Fatalf("ACP: %#v", restored)
			}
			clone := c.Clone()
			clone.Reference.Comment = "edited"
			if r.Comment == "edited" {
				t.Fatal("aliased comment")
			}
		})
	}
}
