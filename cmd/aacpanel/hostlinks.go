package main

import (
	"log"
	"os"

	"aacpanel/internal/chat"
	"aacpanel/internal/termlink"
	"aacpanel/internal/usage"
)

// hostLinks are the clients of the sockets the host keeps for the service: the
// terminal of the executor, and the chat, the shelf of readings and usage
// collection of the collector.
type hostLinks struct {
	terms *terminals
	chat  *chat.Client
	shelf *chat.ReviewShelf
	usage *usage.Client
}

// linkHost makes the clients of the host's sockets. A path is kept whether its
// socket is there yet or not: the container may come up before the executor
// and the collector — the system docker starts it on a reboot ahead of the
// owner's units, and a restart of either makes its socket anew — and every
// request dials the socket afresh, so each part comes alive the moment its
// socket appears, with no restart of the container.
func linkHost() hostLinks {
	return hostLinks{
		terms: newTerminals(termlink.NewClient(
			hostSocket("session terminal", "AACP_TERM_SOCKET", "/run/aacpanel-exec/term.sock"))),
		chat: chat.New(hostSocket("session chat", "AACP_CHAT_SOCKET", "/host-state/chat/chat.sock")),
		// The shelf of readings answers on a socket of its own: a reading is up
		// to two hundred notes, 8 MB, and the chat socket takes a request up to
		// 1 MiB.
		shelf: &chat.ReviewShelf{
			Socket: hostSocket("shelf of readings", "AACP_REVIEW_SOCKET", "/host-state/reviews/review.sock")},
		usage: usage.New(hostSocket("usage collection", "AACP_USAGE_SOCKET", "/host-state/usage/usage.sock")),
	}
}

// hostSocket reads where a socket of the host is. Whether it is there now goes
// only to the log: a request learns it for itself when it dials.
func hostSocket(what, key, def string) string {
	path := env(key, def)
	if _, err := os.Stat(path); err != nil {
		log.Printf("%s: no socket at %s yet (%v) — it is reached once it appears", what, path, err)
		return path
	}
	log.Printf("%s: %s", what, path)
	return path
}
