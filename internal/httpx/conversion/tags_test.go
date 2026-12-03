package conversion_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/httpx/conversion"
)

// BR-SB-10: each tag value of a storage backend is a JSON string.
func TestTagsFromStrings_EncodesEachValueAsJSONString(t *testing.T) {
	tags := conversion.TagsFromStrings(map[string]string{
		"_opentams_store_name":   "media-prod",
		"_opentams_endpoint_url": "http://minio:9000",
	})

	raw, err := json.Marshal(tags)
	require.NoError(t, err)
	assert.JSONEq(t, `{"_opentams_store_name":"media-prod","_opentams_endpoint_url":"http://minio:9000"}`, string(raw))
}
