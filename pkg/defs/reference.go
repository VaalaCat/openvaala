package defs

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// ReferenceContent 保存用户选取的摘录和该条引用的评论。
type ReferenceContent struct {
	Source  ReferenceSource `json:"source"`
	Excerpt string          `json:"excerpt"`
	Comment string          `json:"comment"`
}

// ReferenceKindBrowserLog 表示网页控制台或异常摘录。
const ReferenceKindBrowserLog = "browser_log"

// ReferenceSource 记录创建时的文件、回复、网页元素或日志位置。
type ReferenceSource struct {
	Kind     string        `json:"kind"`
	Location *FileLocation `json:"location,omitempty"`
	// BrowserElement 只记录网页元素的位置。
	BrowserElement *BrowserElementLocation `json:"browser_element,omitempty"`
	LogLevel       string                  `json:"log_level,omitempty"`
	SourceURL      string                  `json:"source_url,omitempty"`
	Column         int                     `json:"column,omitempty"`
	URI            string                  `json:"uri,omitempty"`
	StartLine      int                     `json:"start_line,omitempty"`
	EndLine        int                     `json:"end_line,omitempty"`
	Ref            string                  `json:"ref,omitempty"`
	ConversationID ConversationID          `json:"conversation_id,omitempty"`
	SessionID      SessionID               `json:"session_id,omitempty"`
	ItemID         ItemID                  `json:"item_id,omitempty"`
}

// BrowserElementLocation 记录点选元素时所在的浏览器会话和元素定位。
type BrowserElementLocation struct {
	// ExecutorID 是运行浏览器的执行器。
	ExecutorID string `json:"executor_id"`
	// SessionName 是 agent-browser 的会话名。
	SessionName string `json:"session_name"`
	// Selector 是定位元素的 CSS 选择器。
	Selector string `json:"selector"`
	// Component 是开发构建可提供的组件名链。
	Component string `json:"component,omitempty"`
}

// referenceTag 读取旧版 ACP 回放中的 XML 引用。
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

// validOrigin 引用来源是否包含对应种类需要的定位信息？
func (s ReferenceSource) validOrigin() bool {
	// 1. 按来源检查文件位置、回复身份或浏览器会话。
	switch s.Kind {
	case "file":
		return s.BrowserElement == nil && s.Location != nil && s.Location.Path != "" && (s.Ref == "HEAD" || s.Ref == "worktree")
	case "reply":
		return s.BrowserElement == nil && s.Location == nil && s.ConversationID != "" && s.SessionID != "" && s.ItemID != ""
	case "browser_element":
		b := s.BrowserElement
		u, err := url.Parse(s.URI)
		return s.Location == nil && b != nil && b.ExecutorID != "" && b.SessionName != "" && b.Selector != "" &&
			err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
	case ReferenceKindBrowserLog:
		u, err := url.Parse(s.URI)
		return s.Location == nil && s.BrowserElement == nil && err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
	}
	return false
}

// ToText 按来源顺序输出引用字段，保留摘录和评论的原文。
func (r *ReferenceContent) ToText() string {
	// 1. 省略空字段，多行值每行缩进两个空格。
	var text strings.Builder
	text.WriteString("<reference>\n")
	field := func(key, value string) {
		if value == "" {
			return
		}
		text.WriteString(key + ": ")
		if strings.Contains(value, "\n") {
			text.WriteString("|\n  ")
			value = strings.ReplaceAll(value, "\n", "\n  ")
		}
		text.WriteString(value)
		text.WriteByte('\n')
	}
	// 2. 先输出来源，再输出正文和评论。
	s := r.Source
	field("kind", s.Kind)
	switch s.Kind {
	case "file":
		l := s.Location
		field("executor_id", l.ExecutorID)
		field("ref", s.Ref)
		field("uri", s.URI)
		field("path", l.Path)
		field("conversation_id", string(l.ConversationID))
		field("session_id", string(l.SessionID))
	case "reply":
		field("conversation_id", string(s.ConversationID))
		field("session_id", string(s.SessionID))
		field("item_id", string(s.ItemID))
	case "browser_element":
		b := s.BrowserElement
		field("executor_id", b.ExecutorID)
		field("agent_browser_session", b.SessionName)
		field("url", s.URI)
		field("component", b.Component)
		field("selector", b.Selector)
	case ReferenceKindBrowserLog:
		field("url", s.URI)
		field("log_level", s.LogLevel)
		field("source_url", s.SourceURL)
		if s.StartLine > 0 {
			field("start_line", strconv.Itoa(s.StartLine))
		}
		if s.Column > 0 {
			field("column", strconv.Itoa(s.Column))
		}
	}
	field("excerpt", r.Excerpt)
	field("comment", r.Comment)
	text.WriteString("</reference>")
	return text.String()
}

// ToACP 文件选区作为资源发送，其余引用只发送文本。
func (r *ReferenceContent) ToACP() []acp.ContentBlock {
	// 1. 文件的摘录只出现在资源块中。
	if r.Source.Kind != "file" {
		return []acp.ContentBlock{acp.TextBlock(r.ToText())}
	}
	source := ReferenceContent{Source: r.Source, Comment: r.Comment}
	return []acp.ContentBlock{acp.ResourceBlock(acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: r.Source.URI, Text: r.Excerpt}}), acp.TextBlock(source.ToText())}
}

// parseReferenceFields 读取顶格字段，保留多行值中缩进和换行。
func parseReferenceFields(tag string) map[string]string {
	// 1. 只处理独立的引用文本块。
	body, ok := strings.CutPrefix(tag, "<reference>\n")
	if !ok {
		return nil
	}
	body, ok = strings.CutSuffix(body, "\n</reference>")
	if !ok {
		return nil
	}
	// 2. 逐行读取字段；单独的竖线只在后续有缩进行时标记多行。
	fields := map[string]string{}
	for body != "" {
		var line string
		line, body, _ = strings.Cut(body, "\n")
		key, value, ok := strings.Cut(line, ": ")
		if !ok || key == "" || strings.TrimSpace(key) != key {
			return nil
		}
		if _, exists := fields[key]; exists {
			return nil
		}
		if value == "|" && strings.HasPrefix(body, "  ") {
			var lines []string
			for strings.HasPrefix(body, "  ") {
				line, body, _ = strings.Cut(body[2:], "\n")
				lines = append(lines, line)
			}
			value = strings.Join(lines, "\n")
		}
		fields[key] = value
	}
	return fields
}

// FromACP 从回放标签或编辑器选区恢复结构化引用。
func (r *ReferenceContent) FromACP(tag string, resource *acp.EmbeddedResource) bool {
	// 1. 读取当前文本格式、旧 XML 或裸文件选区。
	var t referenceTag
	var element *BrowserElementLocation
	fields := parseReferenceFields(tag)
	if fields != nil {
		t.Kind, t.URI, t.Path, t.Ref = fields["kind"], fields["uri"], fields["path"], fields["ref"]
		t.ExecutorID, t.Excerpt, t.Comment = fields["executor_id"], fields["excerpt"], fields["comment"]
		t.ConversationID, t.SessionID, t.ItemID = ConversationID(fields["conversation_id"]), SessionID(fields["session_id"]), ItemID(fields["item_id"])
		if t.Kind == "browser_element" {
			t.URI = fields["url"]
			element = &BrowserElementLocation{ExecutorID: t.ExecutorID, SessionName: fields["agent_browser_session"], Selector: fields["selector"], Component: fields["component"]}
		}
	} else if tag != "" {
		if xml.Unmarshal([]byte(tag), &t) != nil {
			return false
		}
	} else if resource == nil {
		return false
	} else {
		t.Kind = "file"
		t.Ref = "worktree"
	}
	// 2. 只有同一 URI 的文件资源能补充摘录。
	if resource != nil {
		part := resource.Resource.TextResourceContents
		if part == nil || t.Kind != "file" || (tag != "" && part.Uri != t.URI) {
			return false
		}
		t.URI, t.Excerpt = part.Uri, part.Text
	}
	// 3. 恢复对应来源的位置，校验通过后写回。
	s := ReferenceSource{Kind: t.Kind}
	switch t.Kind {
	case "file":
		path, start, end, ok := referenceLines(t.URI)
		if !ok {
			return false
		}
		if t.Path == "" {
			t.Path = path
		}
		s.Location = &FileLocation{Path: t.Path, ConversationID: t.ConversationID, SessionID: t.SessionID, ExecutorID: t.ExecutorID}
		s.URI, s.StartLine, s.EndLine, s.Ref = t.URI, start, end, t.Ref
	case "browser_element":
		s.URI, s.BrowserElement = t.URI, element
	case ReferenceKindBrowserLog:
		s.URI, s.LogLevel, s.SourceURL = fields["url"], fields["log_level"], fields["source_url"]
		s.StartLine, _ = strconv.Atoi(fields["start_line"])
		s.Column, _ = strconv.Atoi(fields["column"])
	case "reply":
		s.ConversationID, s.SessionID, s.ItemID = t.ConversationID, t.SessionID, t.ItemID
	}
	if !s.validOrigin() {
		return false
	}
	*r = ReferenceContent{Source: s, Excerpt: t.Excerpt, Comment: t.Comment}
	return true
}
