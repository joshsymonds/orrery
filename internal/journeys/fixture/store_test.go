package fixture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestProvisionStoreOpensFreshControllerOnce checks that the store path production derives from the world's HOME opens
// a private migrated controller, and that provisioning never replaces a store that already exists.
func TestProvisionStoreOpensFreshControllerOnce(t *testing.T) {
	t.Parallel()
	path, err := store.Path(lookup(map[string]string{"HOME": filepath.Join(t.TempDir(), "home")}))
	if err != nil {
		t.Fatal(err)
	}
	if err = provisionStore(path); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open provisioned store: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + ".postgres")
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("locator mode %v, want private", perm)
	}
	locator, err := os.ReadFile(path + ".postgres")
	if err != nil {
		t.Fatal(err)
	}
	if err = provisionStore(path); err == nil {
		t.Fatal("replaced an existing store")
	}
	if again, readErr := os.ReadFile(path + ".postgres"); readErr != nil || string(again) != string(locator) {
		t.Fatalf("existing locator changed: %v", readErr)
	}
}
