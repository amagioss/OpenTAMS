package conversion

import api "github.com/amagioss/opentams/gen/api"

// TagsFromStrings returns tags in which each value is a JSON string
// (BR-SB-10). It uses FromTags0, because api.NewTagsAdditionalProperties
// takes JSON that is already encoded.
func TagsFromStrings(m map[string]string) api.Tags {
	tags := make(api.Tags, len(m))
	for k, v := range m {
		var p api.Tags_AdditionalProperties
		checkGeneratedInvariant(p.FromTags0(v))
		tags[k] = p
	}
	return tags
}
