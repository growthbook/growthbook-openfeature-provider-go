package growthbook

import (
	"context"
	"sync"
	"testing"
	"time"

	gb "github.com/growthbook/growthbook-golang"
	"github.com/open-feature/go-sdk/openfeature"
)

// recordingLogger captures what GrowthBook was asked to log.
type recordingLogger struct {
	mu     sync.Mutex
	events []recordedEvent
}

type recordedEvent struct {
	name       string
	properties gb.EventProperties
	attributes gb.Attributes
}

// log satisfies gb.EventLogger, which is a func type rather than an interface.
func (r *recordingLogger) log(_ context.Context, name string, properties gb.EventProperties, userCtx *gb.EventUserContext) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var attrs gb.Attributes
	if userCtx != nil {
		attrs = userCtx.Attributes
	}
	r.events = append(r.events, recordedEvent{
		name:       name,
		properties: properties,
		attributes: attrs,
	})
}

func (r *recordingLogger) recorded() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedEvent, len(r.events))
	copy(out, r.events)
	return out
}

func newTrackingProvider(t *testing.T) (*Provider, *recordingLogger) {
	t.Helper()

	logger := &recordingLogger{}
	client, err := gb.NewClient(context.Background(),
		gb.WithJsonFeatures(parityFeatures),
		gb.WithEventLogger(logger.log),
	)
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client, WithTimeout(2*time.Second), WithDataSource(false))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	return provider, logger
}

func TestTrackForwardsEventToGrowthBook(t *testing.T) {
	provider, logger := newTrackingProvider(t)

	details := openfeature.NewTrackingEventDetails(42).Add("sku", "abc-1")
	evalCtx := openfeature.NewEvaluationContext("user-123", map[string]interface{}{"country": "US"})

	provider.Track(context.Background(), "purchase", evalCtx, details)

	events := logger.recorded()
	if len(events) != 1 {
		t.Fatalf("expected exactly one logged event, got %d", len(events))
	}

	event := events[0]
	if event.name != "purchase" {
		t.Errorf("expected event name 'purchase', got %q", event.name)
	}
	if event.properties["sku"] != "abc-1" {
		t.Errorf("expected the sku attribute to be forwarded, got %v", event.properties["sku"])
	}
	if event.properties[trackingValueKey] != float64(42) {
		t.Errorf("expected the numeric value to be folded in, got %v", event.properties[trackingValueKey])
	}
}

// The event must be attributed to the same user the flags are bucketed for,
// which means the targeting key has to arrive as `id` here too.
func TestTrackAttributesEventToTargetingKey(t *testing.T) {
	provider, logger := newTrackingProvider(t)

	evalCtx := openfeature.NewEvaluationContext("user-123", nil)
	provider.Track(context.Background(), "pageview", evalCtx, openfeature.NewTrackingEventDetails(0))

	events := logger.recorded()
	if len(events) != 1 {
		t.Fatalf("expected exactly one logged event, got %d", len(events))
	}
	// A value-less event (the Go API cannot express absence, so zero means
	// unset) must not be stamped with "value": 0.
	if _, present := events[0].properties[trackingValueKey]; present {
		t.Error("a zero/unset tracking value should be omitted from the event properties")
	}
	if got := events[0].attributes["id"]; got != "user-123" {
		t.Errorf("expected the event to carry id=user-123, got %v", got)
	}
	if got := events[0].attributes[openfeature.TargetingKey]; got != "user-123" {
		t.Errorf("expected targetingKey to pass through verbatim, got %v", got)
	}
}

func TestTrackSendsDatetimeAttributesAsISOStrings(t *testing.T) {
	provider, logger := newTrackingProvider(t)

	evalCtx := openfeature.NewEvaluationContext("user-123", map[string]interface{}{
		"signupDate": time.Date(2026, 6, 1, 14, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60)),
	})
	provider.Track(context.Background(), "purchase", evalCtx, openfeature.NewTrackingEventDetails(0))

	events := logger.recorded()
	if len(events) != 1 {
		t.Fatalf("expected exactly one logged event, got %d", len(events))
	}
	if got := events[0].attributes["signupDate"]; got != "2026-06-01T12:00:00.000Z" {
		t.Errorf("expected signupDate as a UTC ISO string, got %v", got)
	}
}

func TestTrackBeforeInitIsANoOp(t *testing.T) {
	logger := &recordingLogger{}
	client, err := gb.NewClient(context.Background(),
		gb.WithJsonFeatures(parityFeatures),
		gb.WithEventLogger(logger.log),
	)
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client, WithDataSource(false))
	// Deliberately not initialized.
	provider.Track(context.Background(), "purchase", openfeature.EvaluationContext{}, openfeature.NewTrackingEventDetails(1))

	if events := logger.recorded(); len(events) != 0 {
		t.Errorf("expected no events before init, got %d", len(events))
	}
}

// Tracking must see the client-level attributes too, layered under the
// evaluation context, just as evaluations do.
func TestTrackPreservesClientAttributes(t *testing.T) {
	logger := &recordingLogger{}
	client, err := gb.NewClient(context.Background(),
		gb.WithJsonFeatures(parityFeatures),
		gb.WithAttributes(gb.Attributes{"deployment": "prod"}),
		gb.WithEventLogger(logger.log),
	)
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}
	provider := NewProvider(client, WithDataSource(false), WithTimeout(2*time.Second))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	provider.Track(context.Background(), "pageview",
		openfeature.NewEvaluationContext("user-123", nil), openfeature.NewTrackingEventDetails(0))

	events := logger.recorded()
	if len(events) != 1 {
		t.Fatalf("expected exactly one logged event, got %d", len(events))
	}
	if got := events[0].attributes["deployment"]; got != "prod" {
		t.Errorf("client-level attribute lost from the tracking user context, got %v", got)
	}
}
