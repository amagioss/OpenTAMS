package main

import (
	"bytes"
	"strings"
	"testing"
)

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
