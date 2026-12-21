package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type adfNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Marks   []adfMark      `json:"marks,omitempty"`
	Content []adfNode      `json:"content,omitempty"`
}

type adfMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

func adfToMarkdown(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var plain string
		if json.Unmarshal(trimmed, &plain) == nil {
			return strings.TrimSpace(plain)
		}
		return ""
	}
	var root adfNode
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return ""
	}
	return strings.TrimSpace(renderADFBlock(root))
}

func renderADFBlocks(nodes []adfNode, sep string) string {
	parts := make([]string, 0, len(nodes))
	for _, n := range nodes {
		rendered := strings.TrimRight(renderADFBlock(n), " \t\n")
		if rendered != "" {
			parts = append(parts, rendered)
		}
	}
	return strings.Join(parts, sep)
}

func renderADFBlock(n adfNode) string {
	switch n.Type {
	case "doc":
		return renderADFBlocks(n.Content, "\n\n")
	case "paragraph":
		return strings.TrimSpace(renderADFInlineSlice(n.Content))
	case "heading":
		level := attrInt(n.Attrs, "level", 2)
		if level < 1 {
			level = 1
		}
		if level > 6 {
			level = 6
		}
		text := strings.TrimSpace(renderADFInlineSlice(n.Content))
		if text == "" {
			return ""
		}
		return strings.Repeat("#", level) + " " + text
	case "bulletList":
		return renderADFList(n.Content, false)
	case "orderedList":
		return renderADFList(n.Content, true)
	case "listItem":
		return renderADFBlocks(n.Content, "\n")
	case "codeBlock":
		lang := attrString(n.Attrs, "language")
		code := renderADFRawText(n.Content)
		return "```" + lang + "\n" + strings.TrimRight(code, "\n") + "\n```"
	case "blockquote":
		body := renderADFBlocks(n.Content, "\n\n")
		if body == "" {
			return ""
		}
		lines := strings.Split(body, "\n")
		for i, ln := range lines {
			lines[i] = "> " + ln
		}
		return strings.Join(lines, "\n")
	case "rule":
		return "---"
	case "panel":
		panelType := strings.ToUpper(attrString(n.Attrs, "panelType"))
		body := renderADFBlocks(n.Content, "\n\n")
		if body == "" {
			return ""
		}
		if panelType != "" {
			return "> **" + panelType + ":** " + strings.ReplaceAll(body, "\n", "\n> ")
		}
		return "> " + strings.ReplaceAll(body, "\n", "\n> ")
	case "expand", "nestedExpand":
		title := attrString(n.Attrs, "title")
		body := renderADFBlocks(n.Content, "\n\n")
		if title != "" && body != "" {
			return "**" + title + "**\n\n" + body
		}
		if title != "" {
			return "**" + title + "**"
		}
		return body
	case "table":
		return renderADFTable(n.Content)
	case "blockCard", "embedCard":
		if u := attrString(n.Attrs, "url"); u != "" {
			return u
		}
		return renderADFInlineSlice(n.Content)
	case "mediaSingle", "mediaGroup":
		return renderADFMedia(n.Content)
	case "media":
		return renderSingleMedia(n.Attrs)
	default:
		if len(n.Content) > 0 {
			if inline := strings.TrimSpace(renderADFInlineSlice(n.Content)); inline != "" {
				return inline
			}
			return renderADFBlocks(n.Content, "\n\n")
		}
		return strings.TrimSpace(renderADFInline(n))
	}
}

func renderADFList(items []adfNode, ordered bool) string {
	var lines []string
	num := 1
	for _, item := range items {
		body := strings.TrimSpace(renderADFBlocks(item.Content, "\n"))
		if body == "" {
			continue
		}
		prefix := "- "
		if ordered {
			prefix = strconv.Itoa(num) + ". "
			num++
		}
		subLines := strings.Split(body, "\n")
		lines = append(lines, prefix+subLines[0])
		indent := strings.Repeat(" ", len(prefix))
		for _, sub := range subLines[1:] {
			lines = append(lines, indent+sub)
		}
	}
	return strings.Join(lines, "\n")
}

func renderADFTable(rows []adfNode) string {
	var out []string
	for rowIdx, row := range rows {
		if row.Type != "tableRow" {
			continue
		}
		cells := make([]string, 0, len(row.Content))
		for _, cell := range row.Content {
			txt := strings.ReplaceAll(strings.TrimSpace(renderADFBlocks(cell.Content, " ")), "\n", " ")
			txt = strings.ReplaceAll(txt, "|", "\\|")
			cells = append(cells, txt)
		}
		if len(cells) == 0 {
			continue
		}
		out = append(out, "| "+strings.Join(cells, " | ")+" |")
		if rowIdx == 0 {
			sep := make([]string, len(cells))
			for i := range sep {
				sep[i] = "---"
			}
			out = append(out, "| "+strings.Join(sep, " | ")+" |")
		}
	}
	return strings.Join(out, "\n")
}

func renderADFMedia(nodes []adfNode) string {
	var parts []string
	for _, n := range nodes {
		if n.Type == "media" {
			if s := renderSingleMedia(n.Attrs); s != "" {
				parts = append(parts, s)
			}
		} else if s := strings.TrimSpace(renderADFBlock(n)); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func renderSingleMedia(attrs map[string]any) string {
	alt := attrString(attrs, "alt")
	if alt == "" {
		alt = attrString(attrs, "id")
	}
	if u := attrString(attrs, "url"); u != "" {
		if alt != "" {
			return fmt.Sprintf("[%s](%s)", alt, u)
		}
		return u
	}
	if alt != "" {
		return "[attachment: " + alt + "]"
	}
	return "[attachment]"
}

func renderADFInlineSlice(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(renderADFInline(n))
	}
	return b.String()
}

func renderADFRawText(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		if n.Type == "text" {
			b.WriteString(n.Text)
		} else if n.Type == "hardBreak" {
			b.WriteByte('\n')
		} else if len(n.Content) > 0 {
			b.WriteString(renderADFRawText(n.Content))
		}
	}
	return b.String()
}

func renderADFInline(n adfNode) string {
	switch n.Type {
	case "text":
		return applyADFMarks(n.Text, n.Marks)
	case "hardBreak":
		return "\n"
	case "mention":
		text := attrString(n.Attrs, "text")
		if text == "" {
			text = attrString(n.Attrs, "id")
		}
		if text == "" {
			return ""
		}
		if strings.HasPrefix(text, "@") {
			return text
		}
		return "@" + text
	case "inlineCard":
		return attrString(n.Attrs, "url")
	case "emoji":
		if text := attrString(n.Attrs, "text"); text != "" {
			return text
		}
		return attrString(n.Attrs, "shortName")
	case "status":
		if text := attrString(n.Attrs, "text"); text != "" {
			return "[" + text + "]"
		}
		return ""
	case "date":
		raw := attrString(n.Attrs, "timestamp")
		if raw == "" {
			if f, ok := n.Attrs["timestamp"].(float64); ok && f > 0 {
				return formatUnixMillisDate(int64(f))
			}
			return ""
		}
		if ms, err := strconv.ParseInt(raw, 10, 64); err == nil && ms > 0 {
			return formatUnixMillisDate(ms)
		}
		return raw
	default:
		if len(n.Content) > 0 {
			return renderADFInlineSlice(n.Content)
		}
		return n.Text
	}
}

func applyADFMarks(text string, marks []adfMark) string {
	out := text
	for _, m := range marks {
		switch m.Type {
		case "code":
			out = "`" + out + "`"
		case "strong":
			out = "**" + out + "**"
		case "em":
			out = "*" + out + "*"
		case "strike":
			out = "~~" + out + "~~"
		case "link":
			href := attrString(m.Attrs, "href")
			if href != "" {
				out = "[" + out + "](" + href + ")"
			}
		}
	}
	return out
}

func attrString(attrs map[string]any, key string) string {
	if attrs == nil {
		return ""
	}
	s, ok := attrs[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func attrInt(attrs map[string]any, key string, fallback int) int {
	if attrs == nil {
		return fallback
	}
	switch v := attrs[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func textToADF(text string) map[string]any {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.TrimSpace(norm)
	if norm == "" {
		return map[string]any{
			"type":    "doc",
			"version": 1,
			"content": []map[string]any{},
		}
	}
	paras := strings.Split(norm, "\n\n")
	content := make([]map[string]any, 0, len(paras))
	for _, p := range paras {
		lines := strings.Split(p, "\n")
		inline := make([]map[string]any, 0, len(lines)*2)
		for i, ln := range lines {
			if i > 0 {
				inline = append(inline, map[string]any{"type": "hardBreak"})
			}
			if ln != "" {
				inline = append(inline, map[string]any{"type": "text", "text": ln})
			}
		}
		if len(inline) == 0 {
			continue
		}
		content = append(content, map[string]any{
			"type":    "paragraph",
			"content": inline,
		})
	}
	return map[string]any{
		"type":    "doc",
		"version": 1,
		"content": content,
	}
}
