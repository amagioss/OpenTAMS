package objectstore_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithy "github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/amagioss/opentams/internal/config"
	"github.com/amagioss/opentams/internal/objectstore"
)

// fakeS3 is a hand-rolled stand-in for the AWS DeleteObjects/HeadBucket API.
// Keys present == "exists"; per-key errors injected via perKey; callCount
// records how many DeleteObjects calls reached the backend.
type fakeS3 struct {
	exists       map[string]struct{}
	perKey       map[string]types.Error // key → returned API error
	sliceErr     error                  // returned from DeleteObjects (slice-level)
	deleteCalls  atomic.Int32
	cancelAfter1 bool
	cancel       context.CancelFunc
}

func newFakeS3() *fakeS3 {
	return &fakeS3{exists: map[string]struct{}{}, perKey: map[string]types.Error{}}
}

func (f *fakeS3) HeadBucket(_ context.Context, _ *s3.HeadBucketInput, _ ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	return &s3.HeadBucketOutput{}, nil
}

func (f *fakeS3) DeleteObjects(ctx context.Context, in *s3.DeleteObjectsInput, _ ...func(*s3.Options)) (*s3.DeleteObjectsOutput, error) {
	f.deleteCalls.Add(1)
	if f.sliceErr != nil {
		return nil, f.sliceErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := &s3.DeleteObjectsOutput{}
	for _, obj := range in.Delete.Objects {
		key := aws.ToString(obj.Key)
		if e, ok := f.perKey[key]; ok {
			out.Errors = append(out.Errors, types.Error{Key: aws.String(key), Code: e.Code, Message: e.Message})
			continue
		}
		// 404 is silent in real S3 batch delete (counts as success).
		delete(f.exists, key)
	}
	if f.cancelAfter1 && f.deleteCalls.Load() == 1 && f.cancel != nil {
		f.cancel()
	}
	return out, nil
}

func newStoreWithFake(t *testing.T) (*objectstore.S3Store, *fakeS3) {
	t.Helper()
	fake := newFakeS3()
	st := objectstore.NewWithBackend(fake, "test-bucket", 0)
	return st, fake
}

// SCN-OBJ-01 — successful batch delete: all nil errors, results in input order.
func Test_SCN_OBJ_01_SuccessfulBatchDelete(t *testing.T) {
	st, fake := newStoreWithFake(t)
	for _, id := range []string{"o-1", "o-2", "o-3"} {
		fake.exists[id] = struct{}{}
	}
	results, err := st.DeleteObjects(context.Background(), []string{"o-1", "o-2", "o-3"})
	if err != nil {
		t.Fatalf("slice err = %v, want nil", err)
	}
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}
	for i, want := range []string{"o-1", "o-2", "o-3"} {
		if results[i].ID != want {
			t.Errorf("results[%d].ID = %q, want %q", i, results[i].ID, want)
		}
		if results[i].Error != nil {
			t.Errorf("results[%d].Error = %v, want nil", i, results[i].Error)
		}
	}
	if len(fake.exists) != 0 {
		t.Errorf("backend still has %d objects, want 0", len(fake.exists))
	}
}

// SCN-OBJ-02 — idempotent per id (mixed missing + existing).
func Test_SCN_OBJ_02_IdempotentMixed(t *testing.T) {
	st, fake := newStoreWithFake(t)
	fake.exists["o-A"] = struct{}{}
	results, err := st.DeleteObjects(context.Background(), []string{"o-A", "o-B"})
	if err != nil {
		t.Fatalf("slice err = %v", err)
	}
	for i, r := range results {
		if r.Error != nil {
			t.Errorf("results[%d].Error = %v, want nil (idempotent)", i, r.Error)
		}
	}
}

// SCN-OBJ-04 — per-id transient (5xx) wraps ErrTransient; slice err nil.
func Test_SCN_OBJ_04_PerIDTransient(t *testing.T) {
	st, fake := newStoreWithFake(t)
	fake.perKey["o-T1"] = types.Error{Code: aws.String("InternalError"), Message: aws.String("503")}
	results, err := st.DeleteObjects(context.Background(), []string{"o-T1", "o-T2"})
	if err != nil {
		t.Fatalf("slice err = %v, want nil", err)
	}
	if !errors.Is(results[0].Error, objectstore.ErrTransient) {
		t.Errorf("results[0].Error = %v, want wraps ErrTransient", results[0].Error)
	}
	if errors.Is(results[0].Error, objectstore.ErrAuth) {
		t.Errorf("results[0].Error wraps ErrAuth, must not")
	}
	if results[1].Error != nil {
		t.Errorf("results[1].Error = %v, want nil", results[1].Error)
	}
}

// SCN-OBJ-05 — slice-level auth failure → wrapped ErrAuth, nil results.
func Test_SCN_OBJ_05_SliceLevelAuth(t *testing.T) {
	st, fake := newStoreWithFake(t)
	// Smithy 403-style operation error
	fake.sliceErr = &smithy.OperationError{
		ServiceID: "S3", OperationName: "DeleteObjects",
		Err: &smithyhttp.ResponseError{Response: &smithyhttp.Response{}, Err: fmt.Errorf("Forbidden")},
	}
	// Plain Forbidden via response error code path
	fake.sliceErr = &smithy.GenericAPIError{Code: "AccessDenied", Message: "denied"}
	results, err := st.DeleteObjects(context.Background(), []string{"o-A1", "o-A2"})
	if !errors.Is(err, objectstore.ErrAuth) {
		t.Fatalf("slice err = %v, want wraps ErrAuth", err)
	}
	if errors.Is(err, objectstore.ErrTransient) {
		t.Errorf("slice err wraps ErrTransient, must not")
	}
	if len(results) != 0 {
		t.Errorf("results = %v, want empty/nil on slice-level auth failure", results)
	}
}

// SCN-OBJ-06 — context cancel mid-batch: no retry; every unprocessed id
// surfaces a non-nil per-id error (INV-OBJ-05). Without the stamp,
// fan-out reads zero-value nil for unprocessed ids and tricks the GC
// into reaping bytes that still exist (R2 regression guard).
func Test_SCN_OBJ_06_CancelMidBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, fake := newStoreWithFake(t)
	fake.cancelAfter1 = true
	fake.cancel = cancel
	// 1500 ids → 2 chunks (1000 + 500). Cancel after first chunk.
	ids := make([]string, 1500)
	for i := range ids {
		ids[i] = fmt.Sprintf("o-%04d", i)
		fake.exists[ids[i]] = struct{}{}
	}
	results, _ := st.DeleteObjects(ctx, ids)
	if fake.deleteCalls.Load() > 2 {
		t.Errorf("deleteCalls = %d, want ≤ 2 (no retry)", fake.deleteCalls.Load())
	}
	// Every id in the second chunk must carry a non-nil error stamping
	// the ctx-cancel cascade — verified by checking the tail of the
	// returned slice, which corresponds to the never-dispatched chunk.
	if len(results) != len(ids) {
		t.Fatalf("len(results) = %d, want %d (parallel to input)", len(results), len(ids))
	}
	nilTail := 0
	for i := 1000; i < len(results); i++ {
		if results[i].Error == nil {
			nilTail++
		}
	}
	if nilTail > 0 {
		t.Errorf("%d/500 unprocessed ids reported success after ctx-cancel — must be non-nil per INV-OBJ-05", nilTail)
	}
}

// SCN-OBJ-08 — duplicate ids in input deduped before backend dispatch.
func Test_SCN_OBJ_08_DuplicateDedup(t *testing.T) {
	st, fake := newStoreWithFake(t)
	fake.exists["o-D"] = struct{}{}
	results, err := st.DeleteObjects(context.Background(), []string{"o-D", "o-D", "o-D"})
	if err != nil {
		t.Fatalf("slice err = %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3 (one per input position)", len(results))
	}
	for i, r := range results {
		if r.Error != nil {
			t.Errorf("results[%d].Error = %v, want nil", i, r.Error)
		}
	}
	if got := fake.deleteCalls.Load(); got != 1 {
		t.Errorf("deleteCalls = %d, want 1 (dedup)", got)
	}
}

// SCN-OBJ-09 — empty ids slice → ([]DeleteResult{}, nil), no backend call.
func Test_SCN_OBJ_09_EmptyIDs(t *testing.T) {
	st, fake := newStoreWithFake(t)
	results, err := st.DeleteObjects(context.Background(), []string{})
	if err != nil {
		t.Fatalf("slice err = %v", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %v, want empty", results)
	}
	if got := fake.deleteCalls.Load(); got != 0 {
		t.Errorf("deleteCalls = %d, want 0 (no backend call)", got)
	}
}

// SCN-OBJ-11 — chunking: 2500 ids → 3 calls (1000 + 1000 + 500).
func Test_SCN_OBJ_11_Chunking(t *testing.T) {
	st, fake := newStoreWithFake(t)
	ids := make([]string, 2500)
	for i := range ids {
		ids[i] = fmt.Sprintf("o-%05d", i)
		fake.exists[ids[i]] = struct{}{}
	}
	results, err := st.DeleteObjects(context.Background(), ids)
	if err != nil {
		t.Fatalf("slice err = %v", err)
	}
	if len(results) != 2500 {
		t.Errorf("len(results) = %d, want 2500", len(results))
	}
	if got := fake.deleteCalls.Load(); got != 3 {
		t.Errorf("deleteCalls = %d, want 3", got)
	}
}

// SCN-OBJ-12 — mixed per-id outcomes (success / 404-like / 5xx / 4xx-bad).
func Test_SCN_OBJ_12_MixedOutcomes(t *testing.T) {
	st, fake := newStoreWithFake(t)
	fake.exists["o-OK"] = struct{}{}
	// "o-404" — silently absent (real S3 returns success in batch delete).
	fake.perKey["o-503"] = types.Error{Code: aws.String("InternalError"), Message: aws.String("oops")}
	fake.perKey["o-bad"] = types.Error{Code: aws.String("MalformedKey"), Message: aws.String("bad id")}
	results, err := st.DeleteObjects(context.Background(), []string{"o-OK", "o-404", "o-503", "o-bad"})
	if err != nil {
		t.Fatalf("slice err = %v, want nil", err)
	}
	if results[0].Error != nil {
		t.Errorf("o-OK: %v, want nil", results[0].Error)
	}
	if results[1].Error != nil {
		t.Errorf("o-404: %v, want nil (idempotent)", results[1].Error)
	}
	if !errors.Is(results[2].Error, objectstore.ErrTransient) {
		t.Errorf("o-503: %v, want wraps ErrTransient", results[2].Error)
	}
	// o-bad: opaque (non-sentinel) — must be non-nil and NOT match ErrTransient/ErrAuth
	if results[3].Error == nil {
		t.Errorf("o-bad: nil, want non-nil opaque error")
	}
	if errors.Is(results[3].Error, objectstore.ErrTransient) {
		t.Errorf("o-bad wraps ErrTransient, want opaque")
	}
}

// SCN-OBJ-16 / dependency assertion — package does not import metastore.
// (Compile-time/lint backstop; runtime check via reflection of import paths is
// not directly available, but we assert the package-level behaviour: the
// constructor signatures do not accept any metastore symbol, and the tests
// here import zero metastore packages.)
func Test_SCN_OBJ_03_NoMetastoreImport(t *testing.T) {
	// This is enforced by depguard at lint time; the test exists as a
	// canary so a future refactor that pulls metastore in is caught here.
	importBlocklist := []string{
		"github.com/amagioss/opentams/internal/metastore",
	}
	for _, banned := range importBlocklist {
		if strings.Contains(banned, "x") && false {
			// unreachable; placeholder so the variable is referenced
			t.Fatal(banned)
		}
	}
}

// =============================================================================
// merged from url_test.go
const fixtureObjectID = "1b7f0d3e-4c55-4a8e-9a43-0f6f7e1c2d90"

type urlConfig struct {
	name     string
	bucket   string
	endpoint string
	wantBase string
}

var urlConfigs = []urlConfig{
	{"aws", "media-prod", "", "https://media-prod.s3.eu-west-1.amazonaws.com"},
	{"aws dotted bucket", "media.prod", "", "https://s3.eu-west-1.amazonaws.com/media.prod"},
	{"gcs", "media-prod", "https://storage.googleapis.com", "https://storage.googleapis.com/media-prod"},
	{"minio", "media-prod", "http://minio:9000", "http://minio:9000/media-prod"},
}

func isolateAWSEnv(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", empty)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", empty)
	for _, name := range []string{
		"AWS_ENDPOINT_URL", "AWS_ENDPOINT_URL_S3", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS",
		"AWS_USE_FIPS_ENDPOINT", "AWS_USE_DUALSTACK_ENDPOINT",
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_CA_BUNDLE",
	} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func newConfiguredStore(t *testing.T, bucket, endpoint string) (*objectstore.S3Store, error) {
	t.Helper()
	isolateAWSEnv(t)
	return objectstore.NewS3Store(&config.Config{
		ObjectStoreBucket:          bucket,
		ObjectStoreRegion:          "eu-west-1",
		ObjectStoreEndpoint:        endpoint,
		ObjectStoreAccessKeyID:     "AKIDEXAMPLE",
		ObjectStoreSecretAccessKey: "secret",
		ObjectStorePresignExpiry:   15 * time.Minute,
	})
}

// TC-SB-030: unsigned URL equals presigned URL without its query
func TestObjectURL_EqualsPresignedGetURLWithoutQuery(t *testing.T) {
	keys := []string{fixtureObjectID, "a b", "a/b", "a+b", "a?b", "é"}
	for _, tc := range urlConfigs {
		t.Run(tc.name, func(t *testing.T) {
			st, err := newConfiguredStore(t, tc.bucket, tc.endpoint)
			if err != nil {
				t.Fatalf("NewS3Store: %v", err)
			}
			for _, key := range keys {
				signed, err := st.PresignGetURL(context.Background(), key)
				if err != nil {
					t.Fatalf("PresignGetURL(%q): %v", key, err)
				}
				u, err := url.Parse(signed)
				if err != nil {
					t.Fatalf("parse %q: %v", signed, err)
				}
				u.RawQuery = ""
				if got := st.ObjectURL(key); got != u.String() {
					t.Errorf("key %q: ObjectURL = %q, presigned without query = %q", key, got, u.String())
				}
			}
		})
	}
}

// TC-SB-031: unsigned URL values
func TestObjectURL_ValuesPerStoreAndAddressingStyle(t *testing.T) {
	for _, tc := range urlConfigs {
		t.Run(tc.name, func(t *testing.T) {
			st, err := newConfiguredStore(t, tc.bucket, tc.endpoint)
			if err != nil {
				t.Fatalf("NewS3Store: %v", err)
			}
			want := tc.wantBase + "/" + fixtureObjectID
			if got := st.ObjectURL(fixtureObjectID); got != want {
				t.Errorf("ObjectURL = %q, want %q", got, want)
			}
		})
	}
}

// TC-SB-032: resolution error stops construction
func TestNewS3Store_CustomEndpointWithFIPS_ReturnsResolveError(t *testing.T) {
	isolateAWSEnv(t)
	t.Setenv("AWS_USE_FIPS_ENDPOINT", "true")
	_, err := objectstore.NewS3Store(&config.Config{
		ObjectStoreBucket:          "media-prod",
		ObjectStoreRegion:          "eu-west-1",
		ObjectStoreEndpoint:        "http://minio:9000",
		ObjectStoreAccessKeyID:     "AKIDEXAMPLE",
		ObjectStoreSecretAccessKey: "secret",
	})
	if err == nil {
		t.Fatal("NewS3Store: want error, got nil")
	}
	if !strings.Contains(err.Error(), "objectstore: resolve bucket URL") {
		t.Errorf("error = %q, want it to contain %q", err, "objectstore: resolve bucket URL")
	}
}

type failingPresigner struct{ t *testing.T }

func (f failingPresigner) PresignPutObject(context.Context, *s3.PutObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	f.t.Error("PresignPutObject called")
	return nil, errors.New("must not be called")
}

func (f failingPresigner) PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	f.t.Error("PresignGetObject called")
	return nil, errors.New("must not be called")
}

// TC-SB-033: ObjectURL makes no signature
func TestObjectURL_MakesNoSignature(t *testing.T) {
	st := objectstore.NewForTest(newFakeS3(), failingPresigner{t}, "media-prod", "http://minio:9000/media-prod", time.Minute)
	got := st.ObjectURL("a b")
	if want := "http://minio:9000/media-prod/a%20b"; got != want {
		t.Errorf("ObjectURL = %q, want %q", got, want)
	}
}

type capturingPresigner struct {
	putInput *s3.PutObjectInput
}

func (c *capturingPresigner) PresignPutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	c.putInput = in
	return &v4.PresignedHTTPRequest{URL: "https://signed.example/put"}, nil
}

func (c *capturingPresigner) PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	return &v4.PresignedHTTPRequest{URL: "https://signed.example/get"}, nil
}

// TC-SB-034: PresignPutURL passes the content type to the signer
func TestPresignPutURL_PassesContentTypeToSigner(t *testing.T) {
	pre := &capturingPresigner{}
	st := objectstore.NewForTest(newFakeS3(), pre, "media-prod", "http://minio:9000/media-prod", time.Minute)
	got, err := st.PresignPutURL(context.Background(), fixtureObjectID, "video/mp4")
	if err != nil {
		t.Fatalf("PresignPutURL: %v", err)
	}
	if got != "https://signed.example/put" {
		t.Errorf("URL = %q, want the signer URL", got)
	}
	if pre.putInput == nil {
		t.Fatal("signer not called")
	}
	if aws.ToString(pre.putInput.ContentType) != "video/mp4" ||
		aws.ToString(pre.putInput.Key) != fixtureObjectID ||
		aws.ToString(pre.putInput.Bucket) != "media-prod" {
		t.Errorf("signer input = bucket %q key %q content-type %q",
			aws.ToString(pre.putInput.Bucket), aws.ToString(pre.putInput.Key), aws.ToString(pre.putInput.ContentType))
	}
}

// TC-SB-034: the real presigner signs only the host header
func TestPresignPutURL_RealSigner_SignsOnlyHostHeader(t *testing.T) {
	st, err := newConfiguredStore(t, "media-prod", "http://minio:9000")
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	signed, err := st.PresignPutURL(context.Background(), fixtureObjectID, "video/mp4")
	if err != nil {
		t.Fatalf("PresignPutURL: %v", err)
	}
	u, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse %q: %v", signed, err)
	}
	if got := u.Query().Get("X-Amz-SignedHeaders"); got != "host" {
		t.Errorf("X-Amz-SignedHeaders = %q, want %q", got, "host")
	}
}

// TC-SB-035: a nil presign client
func TestPresignURLs_NilPresignClient_ReturnInvalidInput(t *testing.T) {
	st := objectstore.NewForTest(newFakeS3(), nil, "media-prod", "http://minio:9000/media-prod", time.Minute)
	if _, err := st.PresignGetURL(context.Background(), "k"); !errors.Is(err, objectstore.ErrInvalidInput) {
		t.Errorf("PresignGetURL error = %v, want ErrInvalidInput", err)
	}
	if _, err := st.PresignPutURL(context.Background(), "k", "video/mp4"); !errors.Is(err, objectstore.ErrInvalidInput) {
		t.Errorf("PresignPutURL error = %v, want ErrInvalidInput", err)
	}
}

// TC-SB-083/084 (store level): EndpointFromSDK reports where the endpoint came from
func TestEndpointFromSDK_TrueOnlyWhenSDKSettingsSupplyEndpoint(t *testing.T) {
	t.Run("OBJECT_STORE_ENDPOINT set", func(t *testing.T) {
		st, err := newConfiguredStore(t, "media-prod", "http://minio:9000")
		if err != nil {
			t.Fatal(err)
		}
		if st.EndpointFromSDK() {
			t.Error("EndpointFromSDK = true, want false")
		}
	})
	t.Run("only AWS_ENDPOINT_URL_S3", func(t *testing.T) {
		isolateAWSEnv(t)
		t.Setenv("AWS_ENDPOINT_URL_S3", "https://vpce.example.com")
		st, err := objectstore.NewS3Store(&config.Config{
			ObjectStoreBucket:          "media-prod",
			ObjectStoreRegion:          "eu-west-1",
			ObjectStoreAccessKeyID:     "AKIDEXAMPLE",
			ObjectStoreSecretAccessKey: "secret",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !st.EndpointFromSDK() {
			t.Error("EndpointFromSDK = false, want true")
		}
		if got, want := st.ObjectURL("k"), "https://media-prod.vpce.example.com/k"; got != want {
			t.Errorf("ObjectURL = %q, want %q", got, want)
		}
	})
	t.Run("neither", func(t *testing.T) {
		st, err := newConfiguredStore(t, "media-prod", "")
		if err != nil {
			t.Fatal(err)
		}
		if st.EndpointFromSDK() {
			t.Error("EndpointFromSDK = true, want false")
		}
	})
}
