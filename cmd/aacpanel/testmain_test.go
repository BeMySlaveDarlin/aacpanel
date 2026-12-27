package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"aacpanel/internal/executor"
	"aacpanel/internal/store"
	"aacpanel/internal/testdb"
)

var (
	sharedDBMu   sync.Mutex
	sharedDBInst *store.Store
)

func TestMain(m *testing.M) {
	// The executor of a test starts this binary for the files of a project move.
	if slices.Contains(os.Args, executor.MoveFlag) {
		var task executor.MoveTask
		err := json.NewDecoder(os.Stdin).Decode(&task)
		if err == nil {
			err = executor.MoveHistory(context.Background(), task)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("{}")
		os.Exit(0)
	}
	os.Exit(testdb.Main(m))
}

// sharedDB returns a single migrated Store for the package run, closed via
// testdb.OnExit before the test database is dropped. Do not use it in tests
// that close the store directly or point at an unreachable DSN.
func sharedDB(t *testing.T) *store.Store {
	t.Helper()
	dsn := testdb.DSN(t)
	sharedDBMu.Lock()
	defer sharedDBMu.Unlock()
	if sharedDBInst == nil {
		db, err := store.New(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Open(context.Background()); err != nil {
			db.Close()
			t.Fatal(err)
		}
		sharedDBInst = db
		testdb.OnExit(func() {
			sharedDBMu.Lock()
			st := sharedDBInst
			sharedDBInst = nil
			sharedDBMu.Unlock()
			if st != nil {
				st.Close()
			}
		})
	}
	t.Cleanup(func() {
		_ = sharedDBInst.UseProjectRoots(nil)
	})
	return sharedDBInst
}
