package action

import "strings"

const (
	PanelContextRestart = "context restart"
	PanelHostShutdown   = "host shutdown"
	PanelRebootRecovery = "reboot recovery"
	PanelSessionStart   = "session start"
	PanelSessionRestart = "session restart"
	PanelSessionConvert = "session convert"
	PanelSessionReset   = "session reset"
	PanelSessionNote    = "the session's note"
	PanelModelRetry     = "model error retry"
)

// IsPanelMessage reports whether text already carries a whole panel-message
// envelope so launch paths do not wrap a panel instruction a second time.
func IsPanelMessage(text string) bool {
	s := strings.TrimSpace(text)
	return strings.HasPrefix(s, "<panel-message ") && strings.HasSuffix(s, "</panel-message>")
}

// PanelMessage keeps the instruction a user prompt so the session obeys it;
// the envelope tells the feed that the panel, rather than the person, wrote it.
func PanelMessage(from, text string) string {
	return panelMessage(from, text, "")
}

// PanelOpening wraps the first message the panel hands a fresh context. An
// empty one stays empty, so the session waits idle rather than reading an
// envelope with nothing in it, and one already in an envelope keeps its own.
func PanelOpening(from, text string) string {
	if strings.TrimSpace(text) == "" || IsPanelMessage(text) {
		return text
	}
	return PanelMessage(from, text)
}

// PanelWords returns the words inside a whole envelope and any other text as
// it is: a report names what the panel said, not the tag around it.
func PanelWords(text string) string {
	if !IsPanelMessage(text) {
		return text
	}
	_, body, _ := strings.Cut(strings.TrimSpace(text), ">")
	return strings.TrimSpace(strings.TrimSuffix(body, "</panel-message>"))
}

func panelMessage(from, text, until string) string {
	attr := ""
	if until != "" {
		attr = " until=\"" + until + "\""
	}
	return "<panel-message from=\"" + from + "\"" + attr + ">\n" + text + "\n</panel-message>"
}
