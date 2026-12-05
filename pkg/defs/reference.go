package defs

import (
	"encoding/xml"
	"fmt"
	acp "github.com/coder/acp-go-sdk"
	"net/url"
	"strconv"
	"strings"
)

// ReferenceContent 保存用户选取的摘录和该条引用的评论。
type ReferenceContent struct {
	Source  ReferenceSource `json:"source"`
	Excerpt string          `json:"excerpt"`
	Comment string          `json:"comment"`
}

// ReferenceSource 记录创建时的文件位置或回复身份。
type ReferenceSource struct {
	Kind           string         `json:"kind"`
	Location       *FileLocation  `json:"location,omitempty"`
	URI            string         `json:"uri,omitempty"`
	StartLine      int            `json:"start_line,omitempty"`
	EndLine        int            `json:"end_line,omitempty"`
	Ref            string         `json:"ref,omitempty"`
	ConversationID ConversationID `json:"conversation_id,omitempty"`
	SessionID      SessionID      `json:"session_id,omitempty"`
	ItemID         ItemID         `json:"item_id,omitempty"`
}
type referenceTag struct {
	XMLName        xml.Name       `xml:"reference"`
	Kind           string         `xml:"kind,attr"`
	URI            string         `xml:"uri,attr,omitempty"`
	Path           string         `xml:"path,attr,omitempty"`
	Ref            string         `xml:"ref,attr,omitempty"`
	ConversationID ConversationID `xml:"conversation_id,attr,omitempty"`
	SessionID      SessionID      `xml:"session_id,attr,omitempty"`
	ExecutorID     string         `xml:"executor_id,attr,omitempty"`
	ItemID         ItemID         `xml:"item_id,attr,omitempty"`
	Excerpt        string         `xml:"excerpt,omitempty"`
	Comment        string         `xml:"comment,omitempty"`
}

// LineRange 返回展示行号：单行如 2，多行如 2-5。
func (s ReferenceSource) LineRange() string {
	if s.StartLine == s.EndLine {
		return strconv.Itoa(s.StartLine)
	}
	return fmt.Sprintf("%d-%d", s.StartLine, s.EndLine)
}

func referenceLines(uri string) (string, int, int, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || !strings.HasPrefix(u.Path, "/") {
		return "", 0, 0, false
	}
	lines, ok := strings.CutPrefix(u.Fragment, "L")
	if !ok {
		return "", 0, 0, false
	}
	first, last, pair := strings.Cut(lines, ":")
	if !pair {
		last = first
	}
	start, e1 := strconv.Atoi(first)
	end, e2 := strconv.Atoi(last)
	return u.Path, start, end, e1 == nil && e2 == nil && start > 0 && end >= start
}
func (r *ReferenceContent) validate() error {
	if r != nil {
		s := r.Source
		if s.Kind == "file" {
			_, start, end, ok := referenceLines(s.URI)
			if !ok || s.StartLine != start || s.EndLine != end {
				return fmt.Errorf("invalid reference lines")
			}
		}
		if s.validOrigin() {
			return nil
		}
	}
	return fmt.Errorf("invalid reference source")
}

func (s ReferenceSource) validOrigin() bool {
	switch s.Kind {
	case "file":
		return s.Location != nil && s.Location.Path != "" && (s.Ref == "HEAD" || s.Ref == "worktree")
	case "reply":
		return s.Location == nil && s.ConversationID != "" && s.SessionID != "" && s.ItemID != ""
	}
	return false
}

func (r *ReferenceContent) tag(excerpt string) string {
	s := r.Source
	t := referenceTag{Kind: s.Kind, URI: s.URI, Ref: s.Ref, ConversationID: s.ConversationID, SessionID: s.SessionID, ItemID: s.ItemID, Excerpt: excerpt, Comment: r.Comment}
	if l := s.Location; l != nil {
		t.Path, t.ConversationID, t.SessionID, t.ExecutorID = l.Path, l.ConversationID, l.SessionID, l.ExecutorID
	}
	data, _ := xml.Marshal(t)
	return string(data)
}

// ToText 把来源、摘录和评论放进一个自足的 XML 文本块。
func (r *ReferenceContent) ToText() string { return r.tag(r.Excerpt) }

// ToACP 按顺序发选区资源与同 URI 的来源评论，回复仅发 XML。
func (r *ReferenceContent) ToACP() []acp.ContentBlock {
	if r.Source.Kind != "file" {
		return []acp.ContentBlock{acp.TextBlock(r.ToText())}
	}
	return []acp.ContentBlock{acp.ResourceBlock(acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: r.Source.URI, Text: r.Excerpt}}), acp.TextBlock(r.tag(""))}
}

// FromACP 从回放标签或编辑器选区恢复结构化引用。
func (r *ReferenceContent) FromACP(tag string, resource *acp.EmbeddedResource) bool {
	var t referenceTag
	if tag != "" {
		if xml.Unmarshal([]byte(tag), &t) != nil {
			return false
		}
	} else if resource == nil {
		return false
	} else {
		t.Kind = "file"
		t.Ref = "worktree"
	}
	if resource != nil {
		part := resource.Resource.TextResourceContents
		if part == nil || t.Kind != "file" || (tag != "" && part.Uri != t.URI) {
			return false
		}
		t.URI, t.Excerpt = part.Uri, part.Text
	}
	s := ReferenceSource{Kind: t.Kind}
	if t.Kind == "file" {
		path, start, end, ok := referenceLines(t.URI)
		if !ok {
			return false
		}
		if t.Path == "" {
			t.Path = path
		}
		s.Location = &FileLocation{Path: t.Path, ConversationID: t.ConversationID, SessionID: t.SessionID, ExecutorID: t.ExecutorID}
		s.URI, s.StartLine, s.EndLine, s.Ref = t.URI, start, end, t.Ref
	} else {
		s.ConversationID, s.SessionID, s.ItemID = t.ConversationID, t.SessionID, t.ItemID
	}
	if !s.validOrigin() {
		return false
	}
	*r = ReferenceContent{Source: s, Excerpt: t.Excerpt, Comment: t.Comment}
	return true
}
