package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestUsageSourcesAccountRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.db")
	seedMigrated(t, path)
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	r := NewReader(path)
	a := UsageAccount{ID: "a", Name: "first", Provider: "claude", Kind: KindSubscription}
	b := UsageAccount{ID: "b", Name: "second", Provider: "codex", Kind: KindSubscription}
	revision := checkUsageAccounts(t, r, "")
	addUsageAccount(t, s, a)
	revision = advancedUsageRevision(t, r, revision, "", a)
	addUsageAccount(t, s, b)
	revision = advancedUsageRevision(t, r, revision, "", a, b)
	renamed, err := s.RenameAccount(t.Context(), a.ID, "renamed")
	if err != nil {
		t.Fatal(err)
	}
	a.Name = renamed.Name
	revision = advancedUsageRevision(t, r, revision, "", a, b)
	if got := checkUsageAccounts(t, r, "", a, b); got != revision {
		t.Fatalf("repeated read changed revision from %d to %d", revision, got)
	}

	t.Run("DefaultOnly", func(t *testing.T) {
		for _, id := range []string{a.ID, b.ID, ""} {
			if err := s.SetDefault(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			revision = advancedUsageRevision(t, r, revision, id, a, b)
		}
	})
	t.Run("Rollback", func(t *testing.T) {
		abort := errors.New("abort account change")
		err := s.write(t.Context(), func(q *sqlcgen.Queries) error {
			if err := q.DeleteLLMAccount(t.Context(), a.ID); err != nil {
				return err
			}
			pending, err := q.UsageAccountRevision(t.Context())
			if err != nil {
				return err
			}
			if pending <= revision {
				t.Errorf("delete inside transaction: revision %d, want above %d", pending, revision)
			}
			if got := checkUsageAccounts(t, r, "", a, b); got != revision {
				t.Errorf("reader saw uncommitted revision %d, want %d", got, revision)
			}
			return abort
		})
		if !errors.Is(err, abort) {
			t.Fatal(err)
		}
		if got := checkUsageAccounts(t, r, "", a, b); got != revision {
			t.Fatalf("rollback changed revision from %d to %d", revision, got)
		}
	})
	if err = s.RemoveAccount(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	revision = advancedUsageRevision(t, r, revision, "", b)
	if err = s.RemoveAccount(t.Context(), b.ID); err != nil {
		t.Fatal(err)
	}
	revision = advancedUsageRevision(t, r, revision, "")
	t.Run("Reopen", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err = Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if got := checkUsageAccounts(t, r, ""); got != revision {
			t.Fatalf("reopened revision %d, want %d", got, revision)
		}
		addUsageAccount(t, s, b)
		advancedUsageRevision(t, r, revision, "", b)
	})
	t.Run("Upgrade", func(t *testing.T) {
		old, provider := storeAtVersion(t, 239)
		if _, err := old.db.ExecContext(
			t.Context(),
			`INSERT INTO llm_accounts (id,name,provider,token,fingerprint,created)
			VALUES (?, ?, ?, '', '', 123)`,
			a.ID,
			a.Name,
			a.Provider,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := old.db.ExecContext(
			t.Context(),
			"INSERT INTO account_default (id, account) VALUES (1, ?)",
			a.ID,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := provider.UpTo(t.Context(), 245); err != nil {
			t.Fatal(err)
		}
		reader := &Reader{pool: old.read.DB, pooled: true}
		before := checkUsageAccounts(t, reader, a.ID, a)
		if _, err := old.db.ExecContext(t.Context(), "DELETE FROM account_default"); err != nil {
			t.Fatal(err)
		}
		advancedUsageRevision(t, reader, before, "", a)
	})
}

func addUsageAccount(t *testing.T, s *Store, account UsageAccount) {
	t.Helper()
	added, err := s.AddAccount(t.Context(), NewAccount{
		ID: account.ID, Name: account.Name, Provider: account.Provider, Created: 123,
	})
	if err != nil {
		t.Fatal(err)
	}
	if added.Created != 123 {
		t.Fatalf("account %s created at %d, want same second 123", added.ID, added.Created)
	}
}

func checkUsageAccounts(t *testing.T, r *Reader, def string, want ...UsageAccount) int64 {
	t.Helper()
	got, err := ReadUsageAccountListing(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision <= 0 || got.Default != def || !slices.Equal(got.Accounts, want) {
		t.Fatalf("listing %+v, want positive revision, default %q and accounts %+v", got, def, want)
	}
	return got.Revision
}

func advancedUsageRevision(t *testing.T, r *Reader, before int64, def string, want ...UsageAccount) int64 {
	t.Helper()
	after := checkUsageAccounts(t, r, def, want...)
	if after <= before {
		t.Fatalf("revision %d did not advance past %d", after, before)
	}
	return after
}
