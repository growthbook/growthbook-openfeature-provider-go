package growthbook

import (
	"context"

	gb "github.com/growthbook/growthbook-golang"
	"github.com/open-feature/go-sdk/openfeature"
)

// trackingValueKey is where OpenFeature's distinguished numeric value is placed
// in the GrowthBook event properties. TrackingEventDetails keeps that value
// separate from the free-form attributes, while GrowthBook takes a single
// properties map.
const trackingValueKey = "value"

// Track forwards an OpenFeature tracking event to GrowthBook.
//
// The evaluation context becomes the GrowthBook user context, so events are
// attributed to the same user that flag evaluations are bucketed for -- the
// targeting key is mapped to "id" exactly as it is during evaluation.
//
// Events are dropped with a warning by GrowthBook unless an event logger or a
// tracking plugin is configured on the client. Tracking never fails the calling
// path: a context that cannot be applied is skipped rather than returned as an
// error, since the Tracker interface has no way to report one.
func (p *Provider) Track(ctx context.Context, trackingEventName string, evaluationContext openfeature.EvaluationContext, details openfeature.TrackingEventDetails) {
	if p.Status() != openfeature.ReadyState || p.gbClient == nil {
		return
	}

	attrs := toAttributes(flattenEvaluationContext(evaluationContext))

	// Overrides, not WithAttributes: tracking must see the same attribute set
	// evaluations do -- the evaluation context layered over the client-level
	// attributes -- or events lose the client-configured dimensions.
	client, err := p.gbClient.WithAttributeOverrides(attrs)
	if err != nil {
		return
	}

	client.LogEvent(ctx, trackingEventName, trackingProperties(details))
}

// flattenEvaluationContext mirrors what the SDK does before an evaluation:
// the targeting key travels alongside the attributes under its well-known key.
func flattenEvaluationContext(evalCtx openfeature.EvaluationContext) openfeature.FlattenedContext {
	flat := openfeature.FlattenedContext{}
	for k, v := range evalCtx.Attributes() {
		flat[k] = v
	}
	if key := evalCtx.TargetingKey(); key != "" {
		flat[openfeature.TargetingKey] = key
	}
	return flat
}

// trackingProperties folds the numeric value in alongside the attributes.
//
// The Go SDK's TrackingEventDetails cannot express an absent value -- the field
// is a plain float64 -- so zero is treated as unset and omitted, rather than
// stamping every value-less event (pageviews, clicks) with "value": 0. An
// explicit zero that must be recorded can be sent as a regular attribute.
func trackingProperties(details openfeature.TrackingEventDetails) gb.EventProperties {
	attributes := details.Attributes()

	properties := make(gb.EventProperties, len(attributes)+1)
	for k, v := range attributes {
		properties[k] = v
	}
	if value := details.Value(); value != 0 {
		properties[trackingValueKey] = value
	}

	return properties
}
