package growthbook

import (
	"context"
	"testing"
	"time"

	gb "github.com/growthbook/growthbook-golang"
	"github.com/open-feature/go-sdk/openfeature"
)

// parityFeatures exercises the paths where the provider previously reported the
// wrong thing: a percentage rollout (needs a bucketing id), an experiment (needs
// SPLIT and a variation identifier), and a non-integral number.
const parityFeatures = `{
  "id-gated-flag": {
    "defaultValue": false,
    "rules": [{
      "id": "id-gate-rule",
      "condition": {"id": {"$exists": true}},
      "force": true
    }]
  },
  "forced-flag": {
    "defaultValue": false,
    "rules": [{"id": "forced-rule", "condition": {"country": "US"}, "force": true}]
  },
  "exp-flag": {
    "defaultValue": "control",
    "rules": [{
      "id": "exp-rule",
      "key": "my-experiment",
      "variations": ["control", "treatment"],
      "coverage": 1.0,
      "weights": [0.5, 0.5],
      "hashAttribute": "id"
    }]
  },
  "date-flag": {
    "defaultValue": false,
    "rules": [{
      "id": "date-rule",
      "condition": {"signupDate": {"$gt": "2026-01-01T00:00:00.000Z"}},
      "force": true
    }]
  },
  "nested-date-flag": {
    "defaultValue": false,
    "rules": [{
      "id": "nested-date-rule",
      "condition": {"company.createdAt": {"$gt": "2026-01-01T00:00:00.000Z"}},
      "force": true
    }]
  },
  "date-list-flag": {
    "defaultValue": false,
    "rules": [{
      "id": "date-list-rule",
      "condition": {"visits": {"$elemMatch": {"$gt": "2026-01-01T00:00:00.000Z"}}},
      "force": true
    }]
  },
  "order-date-flag": {
    "defaultValue": false,
    "rules": [{
      "id": "order-date-rule",
      "condition": {"orders": {"$elemMatch": {"placedAt": {"$gt": "2026-01-01T00:00:00.000Z"}}}},
      "force": true
    }]
  },
  "plain-flag": {"defaultValue": true},
  "int-flag": {"defaultValue": 42},
  "fractional-flag": {"defaultValue": 3.9}
}`

func newParityProvider(t *testing.T) *Provider {
	t.Helper()

	client, err := gb.NewClient(context.Background(), gb.WithJsonFeatures(parityFeatures))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client, WithTimeout(2*time.Second), WithDataSource(false))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	return provider
}

// --- targeting key ---------------------------------------------------------

// A targeting key alone used to leave GrowthBook with no bucketing id, so a rule
// gated on `id` never matched and the flag looked disabled.
//
// The gate uses full coverage deliberately: with partial coverage the outcome
// also depends on where the id hashes, and a test that merely compares the two
// context shapes passes when both happen to fall outside the bucket.
func TestTargetingKeyReachesGrowthBookAsID(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.BooleanEvaluation(context.Background(), "id-gated-flag", false,
		openfeature.FlattenedContext{openfeature.TargetingKey: "user-123"})

	if !result.Value {
		t.Error("a rule gated on `id` did not match: the targeting key never reached GrowthBook")
	}
	if result.Reason != openfeature.TargetingMatchReason {
		t.Errorf("expected TARGETING_MATCH, got %v", result.Reason)
	}
}

// Without any subject there is nothing to bucket on, and the gate must not match.
func TestNoTargetingKeyLeavesRuleUnmatched(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.BooleanEvaluation(context.Background(), "id-gated-flag", false,
		openfeature.FlattenedContext{"country": "US"})

	if result.Value {
		t.Error("the id gate matched without any id in the context")
	}
}

func TestExplicitIDWinsOverTargetingKey(t *testing.T) {
	attrs := toAttributes(openfeature.FlattenedContext{
		openfeature.TargetingKey: "from-targeting-key",
		"id":                     "explicit",
	})

	if attrs["id"] != "explicit" {
		t.Errorf("expected the explicit id to win, got %v", attrs["id"])
	}
}

// The provider forwarded the flattened context verbatim before the id mapping
// existed, so rules written against a "targetingKey" attribute must keep
// matching: the key is passed through under its own name as well as mapped.
func TestTargetingKeyIsAlsoPreservedVerbatim(t *testing.T) {
	attrs := toAttributes(openfeature.FlattenedContext{openfeature.TargetingKey: "user-123"})

	if attrs["id"] != "user-123" {
		t.Errorf("expected id to be set from the targeting key, got %v", attrs["id"])
	}
	if attrs[openfeature.TargetingKey] != "user-123" {
		t.Errorf("expected targetingKey to also pass through verbatim, got %v", attrs[openfeature.TargetingKey])
	}
}

// --- datetimes -------------------------------------------------------------

// OpenFeature contexts may carry datetimes, but GrowthBook reads a time.Time as
// null, so a date rule never matched and the flag silently returned its default.
func TestDatetimeAttributesMatchDateRules(t *testing.T) {
	provider := newParityProvider(t)

	after := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	before := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	// Local date is 2026, but the instant is still 2025 in UTC.
	beforeInUTC := time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))

	tests := []struct {
		name  string
		flag  string
		attrs openfeature.FlattenedContext
		want  bool
	}{
		{"ISO string", "date-flag", openfeature.FlattenedContext{"signupDate": "2026-06-01T12:00:00.000Z"}, true},
		{"time.Time after", "date-flag", openfeature.FlattenedContext{"signupDate": after}, true},
		{"time.Time before", "date-flag", openfeature.FlattenedContext{"signupDate": before}, false},
		{"time.Time before once in UTC", "date-flag", openfeature.FlattenedContext{"signupDate": beforeInUTC}, false},
		{"pointer", "date-flag", openfeature.FlattenedContext{"signupDate": &after}, true},
		{"nil pointer", "date-flag", openfeature.FlattenedContext{"signupDate": (*time.Time)(nil)}, false},
		{"nested", "nested-date-flag", openfeature.FlattenedContext{"company": map[string]interface{}{"createdAt": after}}, true},
		{"list", "date-list-flag", openfeature.FlattenedContext{"visits": []interface{}{before, after}}, true},
		{"typed list", "date-list-flag", openfeature.FlattenedContext{"visits": []time.Time{before, after}}, true},
		{"typed map", "nested-date-flag", openfeature.FlattenedContext{"company": map[string]time.Time{"createdAt": after}}, true},
		{"list of maps", "order-date-flag", openfeature.FlattenedContext{"orders": []map[string]interface{}{{"placedAt": after}}}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := provider.BooleanEvaluation(context.Background(), tt.flag, false, tt.attrs)
			if result.Value != tt.want {
				t.Errorf("expected %v, got %v (reason %v)", tt.want, result.Value, result.Reason)
			}
		})
	}
}

// The context belongs to the caller, who may reuse it for other providers.
func TestDatetimeConversionLeavesContextUntouched(t *testing.T) {
	createdAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	company := map[string]interface{}{"createdAt": createdAt}
	visits := []interface{}{createdAt}

	toAttributes(openfeature.FlattenedContext{"company": company, "visits": visits})

	if company["createdAt"] != createdAt {
		t.Errorf("expected the nested map to be left alone, got %v", company["createdAt"])
	}
	if visits[0] != createdAt {
		t.Errorf("expected the list to be left alone, got %v", visits[0])
	}
}

// --- reason mapping --------------------------------------------------------

func TestExperimentReportsSplit(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.StringEvaluation(context.Background(), "exp-flag", "fallback",
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Reason != openfeature.SplitReason {
		t.Errorf("expected SPLIT for an experiment, got %v", result.Reason)
	}
	// The variant must identify the assigned variation, not the rule that
	// started the experiment.
	if result.Variant == "exp-rule" {
		t.Error("variant is the rule id; expected the assigned variation")
	}
	if result.Variant != "my-experiment" && result.Variant != "0" && result.Variant != "1" {
		t.Errorf("unexpected variant %q", result.Variant)
	}
}

func TestForcedRuleReportsTargetingMatch(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.BooleanEvaluation(context.Background(), "forced-flag", false,
		openfeature.FlattenedContext{"id": "user-123", "country": "US"})

	if result.Reason != openfeature.TargetingMatchReason {
		t.Errorf("expected TARGETING_MATCH for a forced rule, got %v", result.Reason)
	}
	if result.Variant != "forced-rule" {
		t.Errorf("expected the rule id as the variant, got %q", result.Variant)
	}
	if got := result.FlagMetadata["ruleId"]; got != "forced-rule" {
		t.Errorf("expected the rule id in flag metadata, got %v", got)
	}
}

// For experiments the variant carries the variation, so the rule id must still
// be reachable through flag metadata (parity with the JS providers).
func TestExperimentExposesRuleIDInMetadata(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.StringEvaluation(context.Background(), "exp-flag", "fallback",
		openfeature.FlattenedContext{"id": "user-123"})

	if got := result.FlagMetadata["ruleId"]; got != "exp-rule" {
		t.Errorf("expected the experiment rule id in flag metadata, got %v", got)
	}
}

// A plain default has no producing rule, so metadata must not carry an empty one.
func TestDefaultOmitsRuleIDFromMetadata(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.BooleanEvaluation(context.Background(), "plain-flag", false,
		openfeature.FlattenedContext{"id": "user-123"})

	if _, present := result.FlagMetadata["ruleId"]; present {
		t.Errorf("expected no ruleId for a plain default, got %v", result.FlagMetadata["ruleId"])
	}
}

// Init must not hold the state lock across the feature fetch: concurrent
// evaluations should fail fast with PROVIDER_NOT_READY, not block until the
// fetch finishes or times out.
func TestEvaluationsFailFastDuringSlowInit(t *testing.T) {
	// An unreachable address makes EnsureLoaded block until the deadline.
	client, err := gb.NewClient(context.Background(),
		gb.WithApiHost("http://127.0.0.1:1"),
		gb.WithClientKey("sdk-test"))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}
	provider := NewProvider(client, WithTimeout(3*time.Second), WithDataSource(true))
	t.Cleanup(provider.Shutdown)

	initDone := make(chan struct{})
	go func() {
		defer close(initDone)
		_ = provider.Init(openfeature.EvaluationContext{})
	}()

	// Give Init a moment to be inside the fetch.
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	result := provider.BooleanEvaluation(context.Background(), "plain-flag", false,
		openfeature.FlattenedContext{"id": "user-123"})
	elapsed := time.Since(start)

	if elapsed > 500*time.Millisecond {
		t.Errorf("evaluation blocked for %v during init; expected a fast PROVIDER_NOT_READY", elapsed)
	}
	if result.Reason != openfeature.ErrorReason {
		t.Errorf("expected ERROR reason during init, got %v", result.Reason)
	}
	<-initDone
}

func TestDefaultValueReportsDefault(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.BooleanEvaluation(context.Background(), "plain-flag", false,
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Reason != openfeature.DefaultReason {
		t.Errorf("expected DEFAULT, got %v", result.Reason)
	}
}

// --- numeric handling ------------------------------------------------------

// A JSON integer arrives as float64, so it has to satisfy IntEvaluation.
func TestIntegralFloatSatisfiesInt(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.IntEvaluation(context.Background(), "int-flag", 0,
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Value != 42 {
		t.Errorf("expected 42, got %v (err: %v)", result.Value, result.ResolutionError.Error())
	}
}

// 3.9 used to be truncated to 3 with no error at all.
func TestFractionalFloatIsNotTruncatedToInt(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.IntEvaluation(context.Background(), "fractional-flag", 7,
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Value == 3 {
		t.Error("3.9 was truncated to 3; expected a type mismatch instead")
	}
	if result.Value != 7 {
		t.Errorf("expected the default value 7, got %v", result.Value)
	}
	if result.Reason != openfeature.ErrorReason {
		t.Errorf("expected ERROR reason, got %v", result.Reason)
	}
}

// The reverse conversion is lossless and stays allowed.
func TestIntFlagSatisfiesFloat(t *testing.T) {
	provider := newParityProvider(t)

	result := provider.FloatEvaluation(context.Background(), "int-flag", 0,
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Value != 42 {
		t.Errorf("expected 42, got %v", result.Value)
	}
}

// --- construction ----------------------------------------------------------

func TestOptionFunctionsConfigureProvider(t *testing.T) {
	client, err := gb.NewClient(context.Background(), gb.WithJsonFeatures(parityFeatures))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client, WithTimeout(7*time.Second), WithDataSource(false))

	if provider.timeout != 7*time.Second {
		t.Errorf("expected the timeout option to apply, got %v", provider.timeout)
	}
	if provider.usesDataSource {
		t.Error("expected WithDataSource(false) to apply")
	}
}

// The pre-Option call style must keep working.
func TestBareValueOptionsStillWork(t *testing.T) {
	client, err := gb.NewClient(context.Background(), gb.WithJsonFeatures(parityFeatures))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client, 7*time.Second, false)

	if provider.timeout != 7*time.Second {
		t.Errorf("expected the bare duration to apply, got %v", provider.timeout)
	}
	if provider.usesDataSource {
		t.Error("expected the bare bool to apply")
	}
}

func TestDefaultsWhenNoOptionsGiven(t *testing.T) {
	client, err := gb.NewClient(context.Background(), gb.WithJsonFeatures(parityFeatures))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}

	provider := NewProvider(client)

	if provider.timeout != defaultTimeout {
		t.Errorf("expected the default timeout, got %v", provider.timeout)
	}
	if !provider.usesDataSource {
		t.Error("expected usesDataSource to default to true")
	}
}

// A nil client used to print a warning to stdout and hand back a provider that
// could never serve features. It now fails Init with an explanation.
func TestNilClientFailsInitInsteadOfPrinting(t *testing.T) {
	provider := NewProvider(nil)

	err := provider.Init(openfeature.EvaluationContext{})
	if err == nil {
		t.Fatal("expected Init to fail for a nil client")
	}
	if provider.Status() != openfeature.ErrorState {
		t.Errorf("expected ErrorState, got %v", provider.Status())
	}
}

// --- attribute merging -------------------------------------------------------

// The evaluation context must layer over attributes configured on the client,
// not replace them: rules depending on client-level attributes silently stopped
// matching when any evaluation context was supplied.
func TestClientAttributesSurviveEvaluationContext(t *testing.T) {
	features := `{"deploy-flag": {"defaultValue": false, "rules": [{"id": "r", "condition": {"deployment": "prod"}, "force": true}]}}`
	client, err := gb.NewClient(context.Background(),
		gb.WithJsonFeatures(features),
		gb.WithAttributes(gb.Attributes{"deployment": "prod"}))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}
	provider := NewProvider(client, WithDataSource(false), WithTimeout(2*time.Second))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	result := provider.BooleanEvaluation(context.Background(), "deploy-flag", false,
		openfeature.FlattenedContext{openfeature.TargetingKey: "user-123"})

	if !result.Value {
		t.Error("the rule on the client-level attribute stopped matching once an evaluation context was supplied")
	}
}

func TestEvaluationContextOverridesClientAttribute(t *testing.T) {
	features := `{"deploy-flag": {"defaultValue": false, "rules": [{"id": "r", "condition": {"deployment": "prod"}, "force": true}]}}`
	client, err := gb.NewClient(context.Background(),
		gb.WithJsonFeatures(features),
		gb.WithAttributes(gb.Attributes{"deployment": "prod"}))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}
	provider := NewProvider(client, WithDataSource(false), WithTimeout(2*time.Second))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	result := provider.BooleanEvaluation(context.Background(), "deploy-flag", false,
		openfeature.FlattenedContext{"deployment": "staging"})

	if result.Value {
		t.Error("an evaluation-context attribute should override the client-level value")
	}
}

// --- cyclic prerequisites ----------------------------------------------------

// A cyclic prerequisite carries a nil value, which the nil-value shortcut used
// to swallow into a plain DEFAULT with no error.
func TestCyclicPrerequisiteReportsParseError(t *testing.T) {
	features := `{
	  "a": {"defaultValue": true, "rules": [{"parentConditions": [{"id": "b", "condition": {"value": true}, "gate": true}]}]},
	  "b": {"defaultValue": true, "rules": [{"parentConditions": [{"id": "a", "condition": {"value": true}, "gate": true}]}]}
	}`
	client, err := gb.NewClient(context.Background(), gb.WithJsonFeatures(features))
	if err != nil {
		t.Fatalf("failed to build GrowthBook client: %v", err)
	}
	provider := NewProvider(client, WithDataSource(false), WithTimeout(2*time.Second))
	if err := provider.Init(openfeature.EvaluationContext{}); err != nil {
		t.Fatalf("provider init failed: %v", err)
	}
	t.Cleanup(provider.Shutdown)

	result := provider.BooleanEvaluation(context.Background(), "a", false,
		openfeature.FlattenedContext{"id": "user-123"})

	if result.Value != false {
		t.Errorf("expected the default value, got %v", result.Value)
	}
	if result.Reason != openfeature.ErrorReason {
		t.Errorf("expected ERROR for a cyclic prerequisite, got %v", result.Reason)
	}
	if result.ResolutionError.Error() == ": " {
		t.Error("expected a resolution error for a cyclic prerequisite, got none")
	}
}
