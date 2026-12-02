package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTempCleanupRetentionPreference(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	if got, err := st.GetTempCleanupRetentionHours(ctx); err != nil || got != 0 {
		t.Fatalf("default retention = %d, err=%v; want 0", got, err)
	}
	if err := st.SetTempCleanupRetentionHours(ctx, 48); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetTempCleanupRetentionHours(ctx); err != nil || got != 48 {
		t.Fatalf("saved retention = %d, err=%v; want 48", got, err)
	}
	for _, invalid := range []int{-1, 87601} {
		if err := st.SetTempCleanupRetentionHours(ctx, invalid); err == nil {
			t.Errorf("SetTempCleanupRetentionHours(%d) succeeded", invalid)
		}
	}
}
