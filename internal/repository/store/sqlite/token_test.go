package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/rcnd-labs/lipot/internal/repository/store"
	"github.com/rcnd-labs/lipot/internal/repository/store/storetest"
)

func TestTokenStore(t *testing.T) {
	storetest.TokenStore(t, func(t *testing.T) (store.TokenStore, func() store.TokenStore) {
		path := filepath.Join(t.TempDir(), "lipot-token.db")
		open := func() *TokenStore {
			s, err := OpenToken(context.Background(), path)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		s := open()
		t.Cleanup(func() { _ = s.Close() })
		return s, func() store.TokenStore {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open()
			return s
		}
	})
}
