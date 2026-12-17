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
// attribute they named. The targeting key is also forwarded under its own name
// for backward compatibility with rules that reference it directly.
func toAttributes(evalCtx openfeature.FlattenedContext) map[string]interface{} {
	attrs := make(map[string]interface{}, len(evalCtx)+1)

	// Everything passes through unchanged, including the targeting key under
	// its own name: the provider historically forwarded the flattened context
	// verbatim, so GrowthBook rules written against a "targetingKey" attribute
	// must keep matching.
	for k, v := range evalCtx {
		attrs[k] = v
	}

	if targetingKey, ok := evalCtx[openfeature.TargetingKey]; ok {
		if _, hasID := attrs["id"]; !hasID {
			attrs["id"] = targetingKey
		}
	}

	return attrs
}
