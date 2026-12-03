package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const backendID = "0b6e6c62-1d7f-5a43-9b2e-4c1f6a7d8e90"

type seenRequest struct {
	method string
	path   string
	query  url.Values
	body   map[string]json.RawMessage
}

func recordingServer(t *testing.T, response string) (*httptest.Server, *[]seenRequest) {
	t.Helper()
	var seen []seenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := seenRequest{method: r.Method, path: r.URL.Path, query: r.URL.Query()}
		if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
			_ = json.Unmarshal(raw, &req.body)
		}
		seen = append(seen, req)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// TC-SB-100: storage create sends storage_id and presigned only when given
// BR-SB-60
func TestStorageCreate_SendsStorageIDAndPresignedWhenGiven(t *testing.T) {
	srv, seen := recordingServer(t, `{}`)

	_, _, err := runCLI(t, srv.URL, "storage", "create", "--flow-id", testUUID,
		"--limit", "1", "--storage-id", backendID, "--presigned=false")

	require.NoError(t, err)
	require.Len(t, *seen, 1)
	body := (*seen)[0].body
	assert.JSONEq(t, `"`+backendID+`"`, string(body["storage_id"]))
	assert.JSONEq(t, `false`, string(body["presigned"]))
	assert.JSONEq(t, `1`, string(body["limit"]))
}

// TC-SB-100: bare --presigned means true
// BR-SB-60
func TestStorageCreate_BarePresignedSendsTrue(t *testing.T) {
	srv, seen := recordingServer(t, `{}`)

	_, _, err := runCLI(t, srv.URL, "storage", "create", "--flow-id", testUUID, "--limit", "1", "--presigned")

	require.NoError(t, err)
	require.Len(t, *seen, 1)
	assert.JSONEq(t, `true`, string((*seen)[0].body["presigned"]))
}

// TC-SB-100: no flags means no storage_id and no presigned
// BR-SB-60
func TestStorageCreate_OmitsStorageIDAndPresignedWhenNotGiven(t *testing.T) {
	srv, seen := recordingServer(t, `{}`)

	_, _, err := runCLI(t, srv.URL, "storage", "create", "--flow-id", testUUID, "--limit", "1")

	require.NoError(t, err)
	require.Len(t, *seen, 1)
	assert.NotContains(t, (*seen)[0].body, "storage_id")
	assert.NotContains(t, (*seen)[0].body, "presigned")
}

// TC-SB-100: a malformed --storage-id fails before any request
// BR-SB-60
func TestStorageCreate_RejectsMalformedStorageIDBeforeRequest(t *testing.T) {
	srv, seen := recordingServer(t, `{}`)

	_, _, err := runCLI(t, srv.URL, "storage", "create", "--flow-id", testUUID,
		"--limit", "1", "--storage-id", "not-a-uuid")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be a canonical lowercase UUID")
	assert.Empty(t, *seen)
}

func segmentGetQuery(t *testing.T, args ...string) url.Values {
	t.Helper()
	srv, seen := recordingServer(t, `[]`)
	_, _, err := runCLI(t, srv.URL, append([]string{"segment", "get", "--flow-id", testUUID}, args...)...)
	require.NoError(t, err)
	require.Len(t, *seen, 1)
	return (*seen)[0].query
}

// TC-SB-101: segment get --presigned=false sends presigned=false
// BR-SB-61
func TestSegmentGet_PresignedFalseIsSent(t *testing.T) {
	q := segmentGetQuery(t, "--presigned=false")

	assert.Equal(t, []string{"false"}, q["presigned"])
}

// TC-SB-101: segment get --presigned=true sends presigned=true
// BR-SB-61
func TestSegmentGet_PresignedTrueIsSent(t *testing.T) {
	q := segmentGetQuery(t, "--presigned=true")

	assert.Equal(t, []string{"true"}, q["presigned"])
}

// TC-SB-102: an empty --accept-get-urls is sent as an empty value
// BR-SB-61
func TestSegmentGet_EmptyAcceptGetURLsIsSentEmpty(t *testing.T) {
	q := segmentGetQuery(t, "--accept-get-urls", "")

	assert.Equal(t, []string{""}, q["accept_get_urls"])
}

// TC-SB-102: an empty --accept-storage-ids is sent as an empty value
// BR-SB-61
func TestSegmentGet_EmptyAcceptStorageIDsIsSentEmpty(t *testing.T) {
	q := segmentGetQuery(t, "--accept-storage-ids", "")

	assert.Equal(t, []string{""}, q["accept_storage_ids"])
}

// TC-SB-102: given values are sent as given
// BR-SB-61
func TestSegmentGet_AcceptFlagsSendGivenValues(t *testing.T) {
	q := segmentGetQuery(t, "--accept-get-urls", "a,b", "--accept-storage-ids", backendID)

	assert.Equal(t, []string{"a,b"}, q["accept_get_urls"])
	assert.Equal(t, []string{backendID}, q["accept_storage_ids"])
}

// TC-SB-103: flags not given are not sent
// BR-SB-61
func TestSegmentGet_OmitsFlagsNotGiven(t *testing.T) {
	q := segmentGetQuery(t)

	assert.NotContains(t, q, "presigned")
	assert.NotContains(t, q, "accept_get_urls")
	assert.NotContains(t, q, "accept_storage_ids")
}

// TC-SB-104: service storage-backends calls GET /service/storage-backends
// BR-SB-62
func TestServiceStorageBackends_CallsEndpointAndPrintsJSON(t *testing.T) {
	srv, seen := recordingServer(t, `[{"id":"`+backendID+`","label":"main"}]`)

	out, _, err := runCLI(t, srv.URL, "service", "storage-backends")

	require.NoError(t, err)
	require.Len(t, *seen, 1)
	assert.Equal(t, http.MethodGet, (*seen)[0].method)
	assert.Equal(t, "/service/storage-backends", (*seen)[0].path)
	var got []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, backendID, got[0]["id"])
}

// TC-SB-104: -o table shows one row with the id column first
// BR-SB-62
func TestServiceStorageBackends_TableHasIDColumnFirst(t *testing.T) {
	srv, _ := recordingServer(t, `[{"tags":{},"default_storage":true,"label":"main","id":"`+backendID+`"}]`)

	out, _, err := runCLI(t, srv.URL, "-o", "table", "service", "storage-backends")

	require.NoError(t, err)
	lines := nonEmptyLines(out)
	require.Len(t, lines, 2, "header plus one row")
	assert.Regexp(t, `^ID\s+LABEL`, lines[0])
	assert.Contains(t, lines[1], backendID)
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// TC-SB-105: help texts equal interface spec section 4
// NFR-SB-U5
func TestHelpTexts_MatchInterfaceSpec(t *testing.T) {
	root := newRootCmd()
	find := func(path ...string) *cobra.Command {
		c, _, err := root.Find(path)
		require.NoError(t, err)
		return c
	}
	assert.Equal(t,
		"storage backend id (a UUID from 'tamsctl service storage-backends'); the default backend when not given",
		find("storage", "create").Flags().Lookup("storage-id").Usage)
	assert.Equal(t,
		"true = presigned put_urls, false = unsigned put_urls (sent only when given; the server default is presigned)",
		find("storage", "create").Flags().Lookup("presigned").Usage)
	assert.Equal(t,
		"filter get_urls: true = presigned only, false = unsigned only (sent only when given)",
		find("segment", "get").Flags().Lookup("presigned").Usage)
	assert.Equal(t, "Query the service", find("service").Short)
	assert.Equal(t, "List the storage backends of the service", find("service", "storage-backends").Short)
}
