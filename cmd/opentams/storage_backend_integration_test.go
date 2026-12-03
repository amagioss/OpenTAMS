//go:build integration

package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/amagioss/opentams/internal/config"
)

// TC-SB-080: serve and gc log the same ID, and gc sweeps rows of that ID
func TestServeAndGC_LogTheSameDerivedStorageID(t *testing.T) {
	e := newGCEnv(t)
	t.Setenv("OPENTAMS_OBJECT_STORE_ID", "")
	cfg, err := config.Load()
	require.NoError(t, err)
	want := uuid.NewSHA1(uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8"),
		[]byte(sharedMinIO(t).Endpoint+"/"+e.bucket)).String()

	e.exec(t, `INSERT INTO objects (id, ref_count, storage_id) VALUES ('derived', 0, $1)`, want)
	e.putKey(t, "derived")

	gcLog, gcLogs := observedLogger()
	require.Equal(t, 0, runGC(context.Background(), cfg, gcLog, true, make(chan struct{})))
	assert.False(t, e.rowExists(t, "objects", "derived"), "row with the derived ID")
	assert.False(t, e.keyExists(t, "derived"), "key of the row with the derived ID")

	serveLog, serveLogs := observedLogger()
	obj, err := openObjectStore(cfg, serveLog)
	require.NoError(t, err)
	_, err = openBackends(cfg, obj, serveLog)
	require.NoError(t, err)

	for name, logs := range map[string][]map[string]any{
		"gc":    contextMaps(gcLogs.FilterMessage("storage backend").All()),
		"serve": contextMaps(serveLogs.FilterMessage("storage backend").All()),
	} {
		require.Len(t, logs, 1, name)
		assert.Equal(t, want, logs[0]["storage_id"], name)
		assert.Equal(t, "derived", logs[0]["id_source"], name)
	}
}

// TC-SB-081: the GC uses the effective ID
func TestGC_DeletesOnlyRowsOfTheEffectiveStorageID(t *testing.T) {
	e := newGCEnv(t)
	e.exec(t, `INSERT INTO objects (id, ref_count, storage_id) VALUES ('own', 0, $1)`, gcStorageID)
	e.exec(t, `INSERT INTO objects (id, ref_count, storage_id) VALUES ('old', 0, 'default')`)
	e.putKey(t, "own")
	e.putKey(t, "old")

	startGC(t, e.cfg, zap.NewNop())

	eventually(t, 30*time.Second, "row own deleted", func() bool { return !e.rowExists(t, "objects", "own") })
	assert.False(t, e.keyExists(t, "own"), "key own")
	assert.True(t, e.rowExists(t, "objects", "old"), "row old")
	assert.True(t, e.keyExists(t, "old"), "key old")
	eventually(t, 30*time.Second, "/metrics has unknown_storage 1", func() bool {
		code, body, err := httpGet(adminURL(e.cfg, "/metrics"))
		return err == nil && code == http.StatusOK &&
			strings.Contains(body, `opentams_gc_backlog{state="unknown_storage",sweep="released"} 1`)
	})
}

func contextMaps(entries []observer.LoggedEntry) []map[string]any {
	out := make([]map[string]any, len(entries))
	for i, entry := range entries {
		out[i] = entry.ContextMap()
	}
	return out
}
