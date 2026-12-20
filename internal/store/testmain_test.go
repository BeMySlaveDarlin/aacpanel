package store

import (
	"context"
	"os"
	"sync"
	"testing"

	"aacpanel/internal/testdb"
)

var (
	sharedMu sync.Mutex
	sharedDB *Store
)

func TestMain(m *testing.M) {
	batchPause = 0
	os.Exit(testdb.Main(m))
}

// sharedStore returns a single migrated Store for the package run, closed via
// testdb.OnExit before the test database is dropped. Do not use it in tests
// that call Close, test Open/migrate itself, or swap roles/DSNs.
func sharedStore(t *testing.T) *Store {
	t.Helper()
	dsn := testdb.DSN(t)
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedDB == nil {
		s, err := New(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Open(context.Background()); err != nil {
			s.Close()
			t.Fatal(err)
		}
		sharedDB = s
		testdb.OnExit(func() {
			sharedMu.Lock()
			st := sharedDB
			sharedDB = nil
			sharedMu.Unlock()
			if st != nil {
				st.Close()
			}
		})
	}
	t.Cleanup(func() {
		_ = sharedDB.UseProjectRoots(nil)
	})
	return sharedDB
}
