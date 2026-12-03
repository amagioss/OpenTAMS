package main

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setValidConfigEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "development")
	t.Setenv("DB_HOST", "localhost")
	t.Setenv("DB_NAME", "x")
	t.Setenv("DB_USER", "x")
	t.Setenv("DB_PASSWORD", "x")
	t.Setenv("OBJECT_STORE_BUCKET", "x")
	t.Setenv("OBJECT_STORE_REGION", "us-east-1")
	t.Setenv("STORAGE_BACKEND_PROVIDER", "s3")
}

func executeCapturingStderr(t *testing.T, args []string) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = writer
	t.Cleanup(func() { os.Stderr = original })
	captured := make(chan string)
	go func() {
		data, _ := io.ReadAll(reader)
		captured <- string(data)
	}()

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(args)
	execErr := root.Execute()

	require.NoError(t, writer.Close())
	return <-captured, execErr
}

// TC-SB-082: a configuration that is not valid stops the process
func TestCommands_StopOnInvalidStorageConfiguration(t *testing.T) {
	commands := map[string][]string{
		"serve":           {"serve"},
		"gc --once":       {"gc", "--once"},
		"migrate version": {"migrate", "version"},
	}
	for name, args := range commands {
		t.Run(name+" rejects an override that is not a UUID", func(t *testing.T) {
			setValidConfigEnv(t)
			t.Setenv("OPENTAMS_OBJECT_STORE_ID", "default")

			_, err := executeCapturingStderr(t, args)

			require.Error(t, err)
			assert.Contains(t, err.Error(),
				`OPENTAMS_OBJECT_STORE_ID: must be a lowercase UUID of version 1 to 5 (the TAMS uuid format), got "default"`)
		})
		t.Run(name+" does not leak user information of the endpoint", func(t *testing.T) {
			setValidConfigEnv(t)
			t.Setenv("OBJECT_STORE_ENDPOINT", "https://AKIA123:s3cr3t@minio:9000")

			stderr, err := executeCapturingStderr(t, args)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "OBJECT_STORE_ENDPOINT: must be an absolute http or https URL")
			assert.NotContains(t, err.Error(), "s3cr3t")
			assert.NotContains(t, stderr, "s3cr3t")
		})
	}
}
