package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/accounttoken"
	"aacpanel/internal/action"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/executor"
)

// The token of an account crosses the socket of the executor and lands in its
// file; the journal of the host, the answer and a refusal say what was done to
// which account, by the print of the token at most, and never the token —
// whether it was put, refused at the door or taken off.
func TestTheAuditKeepsTheTokenOut(t *testing.T) {
	const token = "fake-oat-Token_0123456789abcdefABCDEF-one"
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "layout"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AACP_ROOT", root)
	t.Setenv("HOME", base)
	// The home of a claude account is wired for the native binary.
	if err := os.MkdirAll(filepath.Join(base, ".local", "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, ".local", "bin", "claude"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registry.HomeEnv, "")
	t.Setenv(registry.RegistryEnv, "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("AACP_SESSIONS", t.TempDir())
	journal := &lockedBuffer{}
	was := log.Writer()
	log.SetOutput(journal)
	t.Cleanup(func() { log.SetOutput(was) })

	dir, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	srv := action.NewServer(socket, audited{next: executor.New(nil, "")}, 5*time.Second)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	client := action.NewClient(socket, 5*time.Second)
	account := func(id string, kind action.Kind, auth string, secret *action.Secret) action.Response {
		t.Helper()
		resp, err := client.Do(t.Context(), action.Request{ID: id, Kind: kind, Target: "night", Secret: secret,
			Account: &action.AccountRef{Contour: "work", Agent: "claude", Auth: auth}})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	if made := account("r0", action.AccountMake, "", nil); !made.OK {
		t.Fatalf("the home was not made: %+v", made)
	}
	put := account("r1", action.AccountToken, "", &action.Secret{Text: token})
	if !put.OK || !strings.Contains(put.Detail, accounttoken.Print(token)) {
		t.Fatalf("the put answered %+v", put)
	}
	if raw, _ := os.ReadFile(accounttoken.Path("work", "night")); string(raw) != token {
		t.Fatal("the file does not hold the token")
	}

	// Refused at the door: a client that skipped its own check sends the
	// token with the line it was pasted with.
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(action.Request{ID: "r2", Kind: action.AccountToken, Target: "night",
		Account: &action.AccountRef{Contour: "work", Agent: "claude"},
		Secret:  &action.Secret{Text: "export " + accounttoken.Env + "=" + token}})
	conn.Write(append(body, '\n'))
	var refused action.Response
	if err := json.NewDecoder(conn).Decode(&refused); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if refused.OK || !strings.Contains(refused.Error, "nothing around it") {
		t.Fatalf("a token with the line around it answered %+v", refused)
	}

	off := account("r3", action.AccountUntoken, action.AuthToken, nil)
	if !off.OK {
		t.Fatalf("the take-off answered %+v", off)
	}

	said := journal.String()
	if !strings.Contains(said, "audit phase=done action=account.token target=night") ||
		!strings.Contains(said, "audit phase=done action=account.untoken target=night") ||
		!strings.Contains(said, "rejected: ") {
		t.Fatalf("the journal of the host was not caught:\n%s", said)
	}
	for _, out := range []string{said, put.Error, put.Detail, refused.Error, off.Detail, off.Error} {
		if n := bytes.Count([]byte(out), []byte(token)); n != 0 {
			t.Errorf("the token left its file %d times", n)
		}
	}
}
