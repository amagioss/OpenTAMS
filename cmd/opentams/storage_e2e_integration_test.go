//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/objtest"
)

const wrongStorageProblem = "https://github.com/amagioss/opentams/problems/object-wrong-storage"

type e2eMediaObject struct {
	ObjectID  string `json:"object_id"`
	Presigned *bool  `json:"presigned"`
	PutURL    struct {
		URL         string  `json:"url"`
		ContentType *string `json:"content-type"`
	} `json:"put_url"`
}

type e2eBackend struct {
	ID   string            `json:"id"`
	Tags map[string]string `json:"tags"`
}

func (x *e2eEnv) allocate(t *testing.T, flowID uuid.UUID, body map[string]any, wantStatus int) (e2eMediaObject, []byte) {
	t.Helper()
	code, raw := x.call(t, http.MethodPost, "/tams/v1/flows/"+flowID.String()+"/storage", body)
	require.Equal(t, wantStatus, code, "POST storage: %s", raw)
	if wantStatus != http.StatusCreated {
		return e2eMediaObject{}, raw
	}
	var alloc struct {
		MediaObjects []e2eMediaObject `json:"media_objects"`
	}
	require.NoError(t, json.Unmarshal(raw, &alloc))
	require.Len(t, alloc.MediaObjects, 1)
	return alloc.MediaObjects[0], raw
}

func (x *e2eEnv) storageBackends(t *testing.T) []e2eBackend {
	t.Helper()
	code, raw := x.call(t, http.MethodGet, "/tams/v1/service/storage-backends", nil)
	require.Equal(t, http.StatusOK, code, "GET storage-backends: %s", raw)
	var backends []e2eBackend
	require.NoError(t, json.Unmarshal(raw, &backends))
	require.Len(t, backends, 1)
	return backends
}

func (x *e2eEnv) segmentGetURLs(t *testing.T, flowID uuid.UUID, query string) []map[string]any {
	t.Helper()
	code, raw := x.call(t, http.MethodGet, "/tams/v1/flows/"+flowID.String()+"/segments"+query, nil)
	require.Equal(t, http.StatusOK, code, "GET segments: %s", raw)
	var segs []struct {
		GetURLs []map[string]any `json:"get_urls"`
	}
	require.NoError(t, json.Unmarshal(raw, &segs))
	require.Len(t, segs, 1)
	return segs[0].GetURLs
}

func minioCredentials() aws.Credentials {
	return aws.Credentials{AccessKeyID: objtest.AccessKey, SecretAccessKey: objtest.SecretKey}
}

func doSigned(t *testing.T, method, rawURL string, body []byte, signed bool) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, rawURL, bytes.NewReader(body))
	require.NoError(t, err)
	if signed {
		sum := sha256.Sum256(body)
		hash := hex.EncodeToString(sum[:])
		req.Header.Set("X-Amz-Content-Sha256", hash)
		require.NoError(t, v4.NewSigner().SignHTTP(context.Background(), minioCredentials(), req, hash, "s3", "us-east-1", time.Now()))
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, got
}

func (x *e2eEnv) allocationRow(t *testing.T, id string) (storageID string, expiresAt time.Time) {
	t.Helper()
	require.NoError(t, x.pool.QueryRow(context.Background(),
		`SELECT storage_id, expires_at FROM allocations WHERE id = $1`, id).Scan(&storageID, &expiresAt))
	return storageID, expiresAt
}

// TC-SB-090: SDK write, then read through get_urls (AC-SB-12)
func TestStorageE2E_SDKWriteThenReadThroughGetURLs(t *testing.T) {
	x := newE2EEnv(t)
	flowID := x.putFlow(t)

	backend := x.storageBackends(t)[0]
	bucket := backend.Tags["_opentams_store_name"]
	endpoint := backend.Tags["_opentams_endpoint_url"]
	require.NotEmpty(t, bucket)
	require.NotEmpty(t, endpoint)

	mo, _ := x.allocate(t, flowID, map[string]any{"limit": 1, "presigned": false}, http.StatusCreated)
	assert.Nil(t, mo.Presigned, "presigned key absent")

	data := make([]byte, 1<<20)
	_, err := rand.Read(data)
	require.NoError(t, err)
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(objtest.AccessKey, objtest.SecretKey, ""),
	})
	_, err = client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(mo.ObjectID), Body: bytes.NewReader(data),
	})
	require.NoError(t, err, "SDK PutObject")
	require.Equal(t, http.StatusCreated, x.register(t, flowID, controlledSeg(mo.ObjectID, "[0:0_2:0)")))

	urls := x.segmentGetURLs(t, flowID, "?verbose_storage=true")
	require.Len(t, urls, 2)
	assert.Equal(t, true, urls[0]["presigned"])
	_, hasPresigned := urls[1]["presigned"]
	assert.False(t, hasPresigned, "unsigned entry has no presigned key")
	for i, u := range urls {
		assert.Equal(t, backend.ID, u["storage_id"], "storage_id of entry %d", i)
	}

	code, got := doSigned(t, http.MethodGet, urls[1]["url"].(string), nil, true)
	require.Equal(t, http.StatusOK, code, "SigV4 GET of the unsigned URL")
	assert.True(t, bytes.Equal(data, got), "bytes of the unsigned URL")

	code, got = doSigned(t, http.MethodGet, urls[0]["url"].(string), nil, false)
	require.Equal(t, http.StatusOK, code, "GET of the presigned URL")
	assert.True(t, bytes.Equal(data, got), "bytes of the presigned URL")
}

// TC-SB-091: unsigned put_url with plain HTTP and SigV4 (BR-SB-21)
func TestStorageE2E_UnsignedPutURLAcceptsSigV4Put(t *testing.T) {
	x := newE2EEnv(t)
	flowID := x.putFlow(t)
	mo, _ := x.allocate(t, flowID, map[string]any{"limit": 1, "presigned": false}, http.StatusCreated)
	u, err := url.Parse(mo.PutURL.URL)
	require.NoError(t, err)
	assert.Empty(t, u.RawQuery, "unsigned URL has no query")

	code, body := doSigned(t, http.MethodPut, mo.PutURL.URL, []byte("0123456789abcdef"), true)
	require.Equal(t, http.StatusOK, code, "SigV4 PUT: %s", body)
	assert.True(t, x.keyExists(t, mo.ObjectID))
	assert.Equal(t, http.StatusCreated, x.register(t, flowID, controlledSeg(mo.ObjectID, "[0:0_2:0)")))
}

// TC-SB-092: the presigned flow does not change (BR-SB-21)
func TestStorageE2E_PresignedFlowRoundTripsBytes(t *testing.T) {
	x := newE2EEnv(t)
	flowID := x.putFlow(t)
	mo, _ := x.allocate(t, flowID, map[string]any{"limit": 1}, http.StatusCreated)
	require.NotNil(t, mo.Presigned)
	assert.True(t, *mo.Presigned)

	data := []byte("presigned-flow-bytes")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, mo.PutURL.URL, bytes.NewReader(data))
	require.NoError(t, err)
	if mo.PutURL.ContentType != nil {
		req.Header.Set("Content-Type", *mo.PutURL.ContentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, http.StatusCreated, x.register(t, flowID, controlledSeg(mo.ObjectID, "[0:0_2:0)")))

	urls := x.segmentGetURLs(t, flowID, "")
	require.NotEmpty(t, urls)
	code, got := doSigned(t, http.MethodGet, urls[0]["url"].(string), nil, false)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, data, got)
}

// TC-SB-093: a re-request for an allocation with an old ID (BR-SB-24, BR-SB-50)
func TestStorageE2E_ReRequestOfAllocationWithOldIDIsRejectedUntilMigrated(t *testing.T) {
	x := newE2EEnv(t)
	flowID := x.putFlow(t)
	x.exec(t, `INSERT INTO allocations (id, flow_id, storage_id, expires_at)
		VALUES ('obj-1', $1, 'default', now() + interval '10 minutes')`, flowID)
	_, wantExpiry := x.allocationRow(t, "obj-1")
	newID := x.storageBackends(t)[0].ID

	_, raw := x.allocate(t, flowID, map[string]any{"object_ids": []string{"obj-1"}}, http.StatusBadRequest)
	var problem struct {
		Type string `json:"type"`
	}
	require.NoError(t, json.Unmarshal(raw, &problem))
	assert.Equal(t, wrongStorageProblem, problem.Type)
	gotID, gotExpiry := x.allocationRow(t, "obj-1")
	assert.Equal(t, "default", gotID)
	assert.True(t, wantExpiry.Equal(gotExpiry), "expires_at unchanged")

	ctx := context.Background()
	tx, err := x.pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE objects SET storage_id = $1 WHERE storage_id = 'default'`, newID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE allocations SET storage_id = $1 WHERE storage_id = 'default'`, newID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	var objectsLeft, allocationsLeft int
	require.NoError(t, x.pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM objects WHERE storage_id = 'default'),
		        (SELECT count(*) FROM allocations WHERE storage_id = 'default')`).Scan(&objectsLeft, &allocationsLeft))
	assert.Zero(t, objectsLeft, "objects with the old ID")
	assert.Zero(t, allocationsLeft, "allocations with the old ID")

	mo, _ := x.allocate(t, flowID, map[string]any{"object_ids": []string{"obj-1"}}, http.StatusCreated)
	assert.Equal(t, "obj-1", mo.ObjectID)
	gotID, gotExpiry = x.allocationRow(t, "obj-1")
	assert.Equal(t, newID, gotID)
	assert.True(t, gotExpiry.After(wantExpiry), "expires_at moved later")
}

// TC-SB-094: a re-request with a different presigned value (BR-SB-21, BR-SB-24)
func TestStorageE2E_ReRequestWithDifferentPresignedValue(t *testing.T) {
	x := newE2EEnv(t)
	flowID := x.putFlow(t)

	first, _ := x.allocate(t, flowID, map[string]any{"object_ids": []string{"obj-2"}}, http.StatusCreated)
	require.NotNil(t, first.Presigned)
	assert.True(t, *first.Presigned)
	firstURL, err := url.Parse(first.PutURL.URL)
	require.NoError(t, err)
	assert.NotEmpty(t, firstURL.RawQuery)
	idBefore, expiryBefore := x.allocationRow(t, "obj-2")

	second, raw := x.allocate(t, flowID, map[string]any{"object_ids": []string{"obj-2"}, "presigned": false}, http.StatusCreated)
	var generic struct {
		MediaObjects []map[string]any `json:"media_objects"`
	}
	require.NoError(t, json.Unmarshal(raw, &generic))
	_, hasPresigned := generic.MediaObjects[0]["presigned"]
	assert.False(t, hasPresigned, "presigned key absent")
	assert.Equal(t, "obj-2", second.ObjectID)
	secondURL, err := url.Parse(second.PutURL.URL)
	require.NoError(t, err)
	assert.Empty(t, secondURL.RawQuery, "unsigned URL")

	idAfter, expiryAfter := x.allocationRow(t, "obj-2")
	assert.Equal(t, idBefore, idAfter)
	assert.True(t, expiryAfter.After(expiryBefore), "expires_at moved later")
}
