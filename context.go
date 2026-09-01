package growthbook

import "github.com/open-feature/go-sdk/openfeature"

// toAttributes converts an OpenFeature flattened context into GrowthBook
// attributes.
//
// GrowthBook buckets on the "id" attribute by default, while OpenFeature
// carries the subject in the targeting key. The Go SDK flattens that key into
// the context under the literal name "targetingKey"
// (openfeature.TargetingKey), so without this mapping GrowthBook receives an
// attribute named "targetingKey" and nothing named "id": percentage rollouts
// return their default and experiments never assign a variation, with no error
// to indicate why.
//
// An explicitly supplied "id" wins over the targeting key, so callers who set
// both -- the portable pattern across GrowthBook's providers -- keep the
// attribute they named.
func toAttributes(evalCtx openfeature.FlattenedContext) map[string]interface{} {
	attrs := make(map[string]interface{}, len(evalCtx))

	for k, v := range evalCtx {
		if k == openfeature.TargetingKey {
			continue
		}
		attrs[k] = v
	}

	if targetingKey, ok := evalCtx[openfeature.TargetingKey]; ok {
		if _, hasID := attrs["id"]; !hasID {
			attrs["id"] = targetingKey
		}
	}

	return attrs
}
