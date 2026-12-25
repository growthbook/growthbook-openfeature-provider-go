package growthbook

import (
	"reflect"
	"time"

	"github.com/open-feature/go-sdk/openfeature"
)

// attributeTimeLayout is the format of JavaScript's Date.toISOString.
// GrowthBook compares dates as strings, so every value needs the same width
// and the same zone (UTC) to sort chronologically.
const attributeTimeLayout = "2006-01-02T15:04:05.000Z"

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

	// Everything but datetimes passes through unchanged, including the
	// targeting key under its own name: the provider historically forwarded the
	// flattened context verbatim, so GrowthBook rules written against a
	// "targetingKey" attribute must keep matching.
	for k, v := range evalCtx {
		attrs[k] = toAttributeValue(v)
	}

	if targetingKey, ok := evalCtx[openfeature.TargetingKey]; ok {
		if _, hasID := attrs["id"]; !hasID {
			attrs["id"] = targetingKey
		}
	}

	return attrs
}

// toAttributeValue renders datetimes, which an OpenFeature context may carry at
// any depth, as ISO 8601 strings. GrowthBook has no datetime type: it reads a
// time.Time as null, so date conditions never match, with no error to indicate
// why. Containers are copied, never modified: they belong to the caller.
func toAttributeValue(value interface{}) interface{} {
	switch v := value.(type) {
	case time.Time:
		return v.UTC().Format(attributeTimeLayout)
	case *time.Time:
		if v == nil {
			return nil
		}
		return toAttributeValue(*v)
	}

	// growthbook-golang accepts containers of any type, so typed ones such as
	// []map[string]interface{} have to be converted too.
	ref := reflect.ValueOf(value)
	switch ref.Kind() {
	case reflect.Array, reflect.Slice:
		items := make([]interface{}, ref.Len())
		for i := range items {
			items[i] = toAttributeValue(ref.Index(i).Interface())
		}
		return items
	case reflect.Map:
		if ref.Type().Key().Kind() != reflect.String {
			return value
		}
		fields := make(map[string]interface{}, ref.Len())
		for iter := ref.MapRange(); iter.Next(); {
			fields[iter.Key().String()] = toAttributeValue(iter.Value().Interface())
		}
		return fields
	default:
		return value
	}
}
