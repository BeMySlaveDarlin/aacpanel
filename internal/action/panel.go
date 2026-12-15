package action

import "strings"

const (
	PanelContextRestart = "context restart"
	PanelHostShutdown   = "host shutdown"
	PanelRebootRecovery = "reboot recovery"
	PanelSessionStart   = "session start"
	PanelSessionRestart = "session restart"
	PanelSessionConvert = "session convert"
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

func panelMessage(from, text, until string) string {
	attr := ""
	if until != "" {
		attr = " until=\"" + until + "\""
	}
	return "<panel-message from=\"" + from + "\"" + attr + ">\n" + text + "\n</panel-message>"
}
