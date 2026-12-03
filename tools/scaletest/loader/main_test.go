package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/amagioss/opentams/tools/scaletest/dataset"
)

func TestLoadFunc_WithEmptyStorageID_FailsBeforeUsingThePool(t *testing.T) {
	plan, err := dataset.Compose(dataset.Preset6(1000))
	if err != nil {
		t.Fatalf("compose plan: %v", err)
	}

	err = Load(context.Background(), nil, plan, 42, LoadOptions{})

	if err == nil || !strings.Contains(err.Error(), "--storage-id is required") {
		t.Fatalf("Load with empty StorageID: want the --storage-id error, got %v", err)
	}
}

func TestLoad_WithoutStorageID_FailsBeforeDatabaseAccessAndSaysWhereToFindIt(t *testing.T) {
	t.Setenv("DB_HOST", "")
	root := newRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"load", "--segments=1000"})

	err := root.Execute()

	if err == nil {
		t.Fatal("load without --storage-id: want an error, got nil")
	}
	for _, want := range []string{"--storage-id", `"storage backend"`, "tamsctl service storage-backends"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
